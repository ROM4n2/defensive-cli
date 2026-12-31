package check

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ROM4n2/defensive-cli/v5/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/v5/internal/audit/repomap"
	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

const fixInputAction = "fix the input above and re-run `dfs-cli check`."

type EventKind int

const (
	EventPass EventKind = iota
	EventBlock
	EventNext
	EventFinding
	EventDetail
	EventFail
	EventSkip
	EventNotice
	EventBaseline
	EventIndented
)

type Event struct {
	Kind EventKind
	Text string
}

func resultWithEvents(exitCode int, events []Event) Result {
	return Result{ExitCode: exitCode, Events: events}
}

func errorEvents(reason, action string) []Event {
	return []Event{{Kind: EventBlock, Text: reason}, {Kind: EventNext, Text: action}}
}

func loadCheckConfig(root, version string) (config.Config, []Event, bool, bool) {
	cfg, err := config.Load(root)
	if err != nil {
		var cfgErr *config.ConfigError
		unknownKey := errors.As(err, &cfgErr) && cfgErr.UnknownKey
		if unknownKey {
			recordCheckEventForRoot(root, storage.CLIEventConfigVersionMismatch, version, cfgErr.Error())
		}
		action := "fix .dfs.toml (run `dfs-cli inspect --schema` for valid keys) and re-run `dfs-cli check`."
		var unsupported *config.UnsupportedError
		if errors.As(err, &unsupported) {
			action = config.CoverageGapAction
		}
		return cfg, errorEvents(err.Error(), action), false, unknownKey
	}
	return cfg, nil, true, false
}

func configFailureResult(events []Event, unknownKey bool) Result {
	res := resultWithEvents(1, events)
	res.ConfigUnknownKey = unknownKey
	return res
}

func StopOnly(options Options) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	if _, events, ok, unknownKey := loadCheckConfig(root, options.Version); !ok {
		return configFailureResult(events, unknownKey)
	}
	return resultWithEvents(1, errorEvents("--only applies to --mode pre-commit|ci, not stop", fixInputAction))
}

func loadLeakAllowlist(root string) (leak.Allowlist, error) {
	path := filepath.Join(root, ".dfs", "leak-allowlist")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return leak.DefaultAllowlist(), nil
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return leak.Allowlist{}, readErr
	}
	return leak.ParseAllowlist(data, path)
}

func leakFindingEvents(scope string, pathCount int, findings []leak.Finding, passText, nextText string) ([]Event, bool) {
	if len(findings) > 0 {
		events := []Event{{Kind: EventBlock, Text: fmt.Sprintf("%s: %d finding(s) in staged blobs:", scope, len(findings))}}
		limit := len(findings)
		if limit > 100 {
			limit = 100
		}
		for _, finding := range findings[:limit] {
			events = append(events, Event{Kind: EventFinding, Text: finding.String()})
		}
		if len(findings) > 100 {
			events = append(events, Event{Kind: EventDetail, Text: fmt.Sprintf("... (%d total findings; showing first 100)", len(findings))})
		}
		events = append(events, Event{Kind: EventNext, Text: nextText})
		return events, true
	}
	return []Event{{Kind: EventPass, Text: passText}}, false
}

func runLeakStaged(root string, inWorkTree bool, snap *stagedSnapshot, allowlist leak.Allowlist, extra []*regexp.Regexp) ([]Event, bool) {
	if !inWorkTree {
		return errorEvents("leak(staged): not a git repository: "+root, "run this inside a Git working tree."), true
	}
	snap.load(root)
	if !snap.pathsOK {
		return errorEvents("leak(staged): could not enumerate staged paths.", "check `git status` health, then re-run the gate."), true
	}
	paths := snap.paths
	if len(paths) == 0 {
		return []Event{{Kind: EventPass, Text: "leak(staged): 0 staged files."}}, false
	}
	if !snap.blobsOK {
		return errorEvents(
			"leak(staged): could not read staged blobs (git cat-file --batch).",
			"re-run after `git add` completes; if it persists, inspect the index.",
		), true
	}
	blobs := snap.blobs
	candidates := leak.LFScriptCandidates(paths)
	var attrs map[string]string
	if len(candidates) > 0 {
		if values, attrOK := git.CheckAttrEOL(root, candidates); attrOK {
			attrs = values
		}
	}
	pinned := leak.LFPinnedScripts(paths, attrs)
	diskCRLF := map[string]bool{}
	for rel := range pinned {
		diskPath := filepath.Join(root, filepath.FromSlash(rel))
		info, statErr := os.Stat(diskPath)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		data, readErr := os.ReadFile(diskPath)
		if readErr != nil {
			continue
		}
		if bytes.IndexByte(data, '\r') >= 0 {
			diskCRLF[rel] = true
		}
	}
	findings := leak.CheckStaged(leak.StagedInput{
		Paths: paths, Blobs: blobs, Pinned: pinned, DiskCRLF: diskCRLF,
		Allowlist: allowlist, Extra: extra,
	})
	return leakFindingEvents(
		"leak(staged)", len(paths), findings,
		fmt.Sprintf("leak(staged): verified %d staged file(s).", len(paths)),
		"remove the sensitive content, or add '# dfs-leak-ignore' / a .dfs/leak-allowlist entry.",
	)
}

func runLeakTree(root string, allowlist leak.Allowlist, extra []*regexp.Regexp) ([]Event, bool) {
	paths, ok := git.TrackedPaths(root)
	if !ok {
		return errorEvents("leak(tree): not a git repository: "+root, "run `dfs-cli check --mode ci` inside a Git working tree."), true
	}
	contents := make(map[string][]byte, len(paths))
	unreadable := make([]string, 0)
	for _, rel := range paths {
		diskPath := filepath.Join(root, filepath.FromSlash(rel))
		info, statErr := os.Lstat(diskPath)
		if statErr != nil {
			unreadable = append(unreadable, fmt.Sprintf("%s: %v", rel, statErr))
			continue
		}
		if info.IsDir() {
			continue
		}
		data, readErr := os.ReadFile(diskPath)
		if readErr != nil {
			unreadable = append(unreadable, fmt.Sprintf("%s: %v", rel, readErr))
			continue
		}
		contents[rel] = data
	}
	if len(unreadable) > 0 {
		events := []Event{{Kind: EventBlock, Text: fmt.Sprintf(
			"leak(tree): %d tracked file(s) could not be read; cannot verify:", len(unreadable),
		)}}
		for _, item := range unreadable {
			events = append(events, Event{Kind: EventFinding, Text: item})
		}
		events = append(events, Event{Kind: EventNext, Text: "restore read access to the listed files, then re-run `dfs-cli check --mode ci`."})
		return events, true
	}
	findings := leak.CheckTree(leak.TreeInput{
		Paths: paths, Contents: contents, Allowlist: allowlist, Extra: extra,
	})
	if len(findings) > 0 {
		events := []Event{{Kind: EventBlock, Text: fmt.Sprintf("leak(tree): %d finding(s) in tracked files:", len(findings))}}
		limit := len(findings)
		if limit > 100 {
			limit = 100
		}
		for _, finding := range findings[:limit] {
			events = append(events, Event{Kind: EventFinding, Text: finding.String()})
		}
		if len(findings) > 100 {
			events = append(events, Event{Kind: EventDetail, Text: fmt.Sprintf("... (%d total findings; showing first 100)", len(findings))})
		}
		events = append(events, Event{Kind: EventNext, Text: "purge the content, rotate the secret, or add a narrow allowlist entry."})
		return events, true
	}
	return []Event{{Kind: EventPass, Text: fmt.Sprintf("leak(tree): verified %d tracked file(s).", len(paths))}}, false
}

func dfsIsolationProblems(root string) []string {
	problems := make([]string, 0)
	if out, ok := git.LsFilesText(root, ".dfs"); ok {
		trimmed := strings.TrimSpace(out)
		if trimmed != "" {
			lines := strings.Split(trimmed, "\n")
			problems = append(problems, fmt.Sprintf("%d file(s) under .dfs/ are tracked by git", len(lines)))
		}
	}
	dfsPath := filepath.Join(root, ".dfs")
	if _, err := os.Stat(dfsPath); err == nil && !git.IsIgnored(root, ".dfs/handoff.md") {
		problems = append(problems, ".dfs/ is not git-ignored (add it to .git/info/exclude)")
	}
	return problems
}

func fileExists(path string) (*os.FileInfo, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	return &info, true
}

func EmitBaseline(options Options) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	cfg, events, ok, unknownKey := loadCheckConfig(root, options.Version)
	if !ok {
		return configFailureResult(events, unknownKey)
	}
	switch options.Only {
	case "structure":
		return emitStructureBaseline(root)
	case "", "hygiene":
		return emitHygieneBaseline(root, cfg.GateHygiene)
	default:
		return resultWithEvents(1, errorEvents(
			fmt.Sprintf("--emit-baseline does not apply to step '%s'", options.Only), fixInputAction,
		))
	}
}

func PreCommit(options Options) Result {
	start := time.Now()
	repo := git.ResolveRepoContext(options.ExplicitCwd)
	root := repo.Root
	cfg, events, ok, unknownKey := loadCheckConfig(root, options.Version)
	if !ok {
		return configFailureResult(events, unknownKey)
	}
	if repo.InRepo && repo.GitDir != "" {
		gitDir := repo.GitDir
		defer func() {
			recordSlowCheck(gitDir, "pre-commit", options.Version, time.Since(start))
		}()
		diagnoseOverlayHook(root, options.Version)
	}
	if options.Only != "" && options.Only != "leak" && options.Only != "hygiene" {
		return resultWithEvents(1, errorEvents(
			fmt.Sprintf("--only %s is not valid with --mode pre-commit", options.Only),
			fmt.Sprintf("run `dfs-cli check --mode ci --only %s`, or omit --only.", options.Only),
		))
	}
	allowlist, err := loadLeakAllowlist(root)
	if err != nil {
		return resultWithEvents(1, errorEvents(
			"leak allowlist unreadable: "+err.Error(), "fix .dfs/leak-allowlist syntax and re-commit.",
		))
	}
	extra, err := leak.CompileExtraPatterns(cfg.LeakExtraPatterns)
	if err != nil {
		return resultWithEvents(1, errorEvents(err.Error(), fixInputAction))
	}
	events = nil
	ok = true
	var snap stagedSnapshot
	if options.Only == "" || options.Only == "leak" {
		leakEvents, failed := runLeakStaged(root, repo.InWorkTree, &snap, allowlist, extra)
		events = append(events, leakEvents...)
		if failed {
			ok = false
		}
	}
	if options.Only == "" {
		if problems := dfsIsolationProblems(root); len(problems) > 0 {
			events = append(events, Event{Kind: EventFail, Text: "isolation: " + strings.Join(problems, "; ")})
			ok = false
		}
	}
	if options.Only == "" || options.Only == "hygiene" {
		hygieneEvents, failed, fatal := runHygieneAuditWithSnapshot(root, cfg.GateHygiene, true, &snap)
		if fatal != nil {
			events = append(events, errorEvents(fatal.Error(), fixInputAction)...)
			return resultWithEvents(1, events)
		}
		events = append(events, hygieneEvents...)
		if failed {
			ok = false
		}
		if options.RatchetGuard {
			guardEvents, guardFailed, guardFatal := runHygieneRatchetGuard(root)
			if guardFatal != nil {
				events = append(events, errorEvents(guardFatal.Error(), fixInputAction)...)
				return resultWithEvents(1, events)
			}
			events = append(events, guardEvents...)
			if guardFailed {
				ok = false
			}
		}
	}
	if !ok {
		events = append(events,
			Event{Kind: EventBlock, Text: "pre-commit gate failed (see findings above)"},
			Event{Kind: EventNext, Text: "fix the findings, `git add` the fix, run `dfs-cli check --mode pre-commit`, and commit again."},
		)
		return resultWithEvents(1, events)
	}
	events = append(events, Event{Kind: EventPass, Text: "pre-commit: staged leak + hygiene + .dfs isolation clean."})
	return resultWithEvents(0, events)
}

func runMapStatus(root string, cfg config.Config) ([]Event, bool) {
	mapPath := filepath.Join(root, ".dfs", "repo-map.md")
	info, statErr := os.Stat(mapPath)
	if statErr != nil || !info.Mode().IsRegular() {
		return []Event{{Kind: EventSkip, Text: "step: map-status (no .dfs/repo-map.md in this repository)"}}, false
	}
	input := repomap.Input{Target: root, MapPath: mapPath, MaxStale: cfg.MapMaxStaleCommits}
	if _, ok := git.Toplevel(root); !ok {
		input.InRepo = false
		outcome := repomap.Evaluate(input)
		return []Event{
			{Kind: EventBlock, Text: outcome.Reason},
			{Kind: EventNext, Text: outcome.Action},
			{Kind: EventFail, Text: "step: map-status"},
		}, true
	}
	input.InRepo = true
	data, readErr := os.ReadFile(mapPath)
	if readErr != nil {
		input.ReadError = readErr.Error()
	} else if !utf8.Valid(data) {
		input.ReadError = "invalid UTF-8"
	} else {
		input.Text = string(data)
		head, hasHead := git.HeadFullSHA(root)
		if hasHead {
			input.HeadSHA = head
		}
		gen := repomap.ExtractGeneratedSHA(input.Text)
		if gen != "" && hasHead {
			if git.CommitExists(root, gen) {
				input.CommitExists = true
				distance, stderrText, ok := git.CountCommits(root, gen+"..HEAD")
				input.RevListOK = ok
				input.RevListErr = stderrText
				input.Distance = distance
			}
		}
	}
	outcome := repomap.Evaluate(input)
	if outcome.ExitCode != 0 {
		return []Event{
			{Kind: EventBlock, Text: outcome.Reason},
			{Kind: EventNext, Text: outcome.Action},
			{Kind: EventFail, Text: "step: map-status"},
		}, true
	}
	return []Event{{Kind: EventPass, Text: outcome.Pass}}, false
}
