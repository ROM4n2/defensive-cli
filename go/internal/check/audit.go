package check

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ROM4n2/defensive-cli/go/internal/audit/hygiene"
	"github.com/ROM4n2/defensive-cli/go/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/go/internal/audit/repomap"
	"github.com/ROM4n2/defensive-cli/go/internal/audit/structure"
	"github.com/ROM4n2/defensive-cli/go/internal/config"
	"github.com/ROM4n2/defensive-cli/go/internal/git"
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

func loadCheckConfig(root string) (config.Config, []Event, bool) {
	cfg, err := config.Load(root)
	if err != nil {
		action := fixInputAction
		var unsupported *config.UnsupportedError
		if errors.As(err, &unsupported) {
			action = config.CoverageGapAction
		}
		return cfg, errorEvents(err.Error(), action), false
	}
	return cfg, nil, true
}

func StopOnly(options Options) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	if _, events, ok := loadCheckConfig(root); !ok {
		return resultWithEvents(1, events)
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

func runLeakStaged(root string, allowlist leak.Allowlist, extra []*regexp.Regexp) ([]Event, bool) {
	if !git.IsInsideWorkTree(root) {
		return errorEvents("leak(staged): not a git repository: "+root, "run this inside a Git working tree."), true
	}
	paths, ok := git.StagedPaths(root)
	if !ok {
		return errorEvents("leak(staged): could not enumerate staged paths.", "check `git status` health, then re-run the gate."), true
	}
	if len(paths) == 0 {
		return []Event{{Kind: EventPass, Text: "leak(staged): 0 staged files."}}, false
	}
	blobs, ok := git.CatFileBatch(root, paths)
	if !ok {
		return errorEvents(
			"leak(staged): could not read staged blobs (git cat-file --batch).",
			"re-run after `git add` completes; if it persists, inspect the index.",
		), true
	}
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
	for _, rel := range paths {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		contents[rel] = data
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

func loadHygieneConfig(root string) (hygiene.Config, error) {
	path := filepath.Join(root, filepath.FromSlash(hygiene.ConfigRel))
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return hygiene.DefaultConfig(), nil
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return hygiene.Config{}, fmt.Errorf("cannot read %s: %v", hygiene.ConfigRel, readErr)
	}
	return hygiene.ParseConfig(data)
}

func loadModuleBudgets(root string) (map[string]int, error) {
	path := filepath.Join(root, filepath.FromSlash(hygiene.ModuleBudgetsRel))
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return map[string]int{}, nil
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %v", hygiene.ModuleBudgetsRel, readErr)
	}
	return hygiene.ParseModuleBudgets(data)
}

func readAttributeLines(root string) []string {
	lines := make([]string, 0)
	for _, rel := range []string{".gitattributes", filepath.Join(".git", "info", "attributes")} {
		path := filepath.Join(root, rel)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		lines = append(lines, hygiene.Lines(string(data))...)
	}
	return lines
}

func gitattributesPinFindings(root string, cfg hygiene.Config) []hygiene.Finding {
	if !cfg.RequireEOLPin {
		return nil
	}
	usesGithooks := false
	if info, err := os.Stat(filepath.Join(root, ".githooks")); err == nil && info.IsDir() {
		usesGithooks = true
	} else if strings.Contains(git.ConfigGet(root, "core.hooksPath"), ".githooks") {
		usesGithooks = true
	}
	if !usesGithooks {
		return nil
	}
	return hygiene.CheckGitattributesPins(true, readAttributeLines(root), cfg.RequireEOLPin)
}

func collectHygiene(root string, staged bool) (hygiene.Config, []hygiene.Finding, int, error) {
	cfg, err := loadHygieneConfig(root)
	if err != nil {
		return hygiene.Config{}, nil, 0, err
	}
	moduleBudgets, err := loadModuleBudgets(root)
	if err != nil {
		return hygiene.Config{}, nil, 0, err
	}
	findings := gitattributesPinFindings(root, cfg)

	var paths []string
	var stagedBlobs map[string][]byte
	if staged {
		values, ok := git.StagedPaths(root)
		if !ok {
			return hygiene.Config{}, nil, 0, fmt.Errorf(
				"`git diff --cached --name-only -z --diff-filter=ACMR` failed in %s (git unavailable or not a repository)", root,
			)
		}
		paths = values
		if len(paths) > 0 {
			blobs, blobOK := git.CatFileBatch(root, paths)
			if !blobOK {
				return hygiene.Config{}, nil, 0, fmt.Errorf("git cat-file exited 1")
			}
			stagedBlobs = blobs
		}
	} else {
		values, ok := git.TrackedPaths(root)
		if !ok {
			return hygiene.Config{}, nil, 0, fmt.Errorf("`git ls-files -z` failed in %s (git unavailable or not a repository)", root)
		}
		paths = values
	}

	for _, rel := range paths {
		diskPath := filepath.Join(root, filepath.FromSlash(rel))
		var data []byte
		brokenSymlink := false
		if staged {
			blob, ok := stagedBlobs[rel]
			if !ok {
				continue
			}
			data = blob
			brokenSymlink = isBrokenSymlink(diskPath)
		} else {
			lstat, lstatErr := os.Lstat(diskPath)
			if lstatErr != nil {
				continue
			}
			isSymlink := lstat.Mode()&os.ModeSymlink != 0
			_, statErr := os.Stat(diskPath)
			targetExists := statErr == nil
			if isSymlink && !targetExists {
				brokenSymlink = true
				data = []byte{}
			} else {
				if !isSymlink && !lstat.Mode().IsRegular() {
					continue
				}
				body, readErr := os.ReadFile(diskPath)
				if readErr != nil {
					return hygiene.Config{}, nil, 0, fmt.Errorf("cannot read %s: %v", rel, readErr)
				}
				data = body
			}
		}
		findings = append(findings, hygiene.CheckBlob(rel, data, hygiene.BlobContext{
			Config: cfg, ModuleBudgets: moduleBudgets, BrokenSymlink: brokenSymlink,
		})...)
	}

	existingFiles := make(map[string]bool, len(moduleBudgets))
	for rel := range moduleBudgets {
		info, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		existingFiles[rel] = statErr == nil && info.Mode().IsRegular()
	}
	findings = append(findings, hygiene.StaleModuleBudgets(paths, moduleBudgets, existingFiles)...)
	return cfg, findings, len(paths), nil
}

func isBrokenSymlink(path string) bool {
	lstat, err := os.Lstat(path)
	if err != nil || lstat.Mode()&os.ModeSymlink == 0 {
		return false
	}
	_, statErr := os.Stat(path)
	return statErr != nil
}

func runHygieneAudit(root string, staged bool) ([]Event, bool, error) {
	cfg, findings, pathCount, err := collectHygiene(root, staged)
	if err != nil {
		return nil, false, err
	}
	kept, suppressed := hygiene.ApplyBaselineTolerance(findings, cfg.Ratchet)
	tail := hygiene.SuppressionTail(suppressed)
	scope := "tracked"
	if staged {
		scope = "staged"
	}
	if len(kept) > 0 {
		events := []Event{{Kind: EventBlock, Text: fmt.Sprintf("hygiene: %d issue(s) in %s file(s)%s", len(kept), scope, tail)}}
		for _, finding := range kept {
			events = append(events, Event{Kind: EventFinding, Text: finding.String()})
		}
		return events, true, nil
	}
	events := []Event{{Kind: EventPass, Text: fmt.Sprintf(
		"hygiene: %d %s file(s) (size/lines/paths/conflicts/AST).%s", pathCount, scope, tail,
	)}}
	return events, false, nil
}

func runHygieneRatchetGuard(root string) ([]Event, bool, error) {
	data, ok := git.ShowFile(root, "HEAD:"+hygiene.ConfigRel)
	if !ok {
		return nil, false, fmt.Errorf("ratchet-guard: %s not present at HEAD; commit a baseline first", hygiene.ConfigRel)
	}
	committed, err := hygiene.ParseCommittedRatchet(data)
	if err != nil {
		return nil, false, err
	}
	cfg, err := loadHygieneConfig(root)
	if err != nil {
		return nil, false, err
	}
	raised := hygiene.CompareRatchet(committed, cfg)
	if len(raised) > 0 {
		events := []Event{{Kind: EventBlock, Text: "hygiene ratchet violated — bucket allowances may only decrease:"}}
		for _, item := range raised {
			events = append(events, Event{Kind: EventFinding, Text: item})
		}
		return events, true, nil
	}
	return []Event{{Kind: EventPass, Text: fmt.Sprintf(
		"hygiene ratchet intact (%d buckets, no tolerance increase vs HEAD)", len(cfg.Ratchet),
	)}}, false, nil
}

func emitHygieneBaseline(root string) Result {
	cfg, findings, _, err := collectHygiene(root, false)
	if err != nil {
		return resultWithEvents(1, errorEvents(err.Error(), fixInputAction))
	}
	buckets := hygiene.CountBaselineBuckets(findings)
	commit := git.HeadShortSHA(root)
	payload, err := hygiene.BuildBaselinePayload(cfg.Existing, buckets, commit)
	if err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot encode %s: %v", hygiene.ConfigRel, err), fixInputAction))
	}
	path := filepath.Join(root, filepath.FromSlash(hygiene.ConfigRel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot create data directory: %v", err), fixInputAction))
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot write %s: %v", hygiene.ConfigRel, err), fixInputAction))
	}
	events := []Event{{Kind: EventBaseline, Text: fmt.Sprintf("wrote %s at commit %s:", hygiene.ConfigRel, commit)}}
	for _, key := range hygiene.SortedBucketKeys(buckets) {
		events = append(events, Event{Kind: EventIndented, Text: fmt.Sprintf("%s = %d", key, buckets[key])})
	}
	return resultWithEvents(0, events)
}

func loadStructureConfig(root string) (structure.Config, error) {
	path := filepath.Join(root, filepath.FromSlash(structure.ConfigRel))
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return structure.DefaultConfig(), nil
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return structure.Config{}, fmt.Errorf("cannot read %s: %v", structure.ConfigRel, readErr)
	}
	if !utf8.Valid(data) {
		return structure.Config{}, fmt.Errorf("cannot read %s: invalid UTF-8", structure.ConfigRel)
	}
	return structure.ParseConfig(data)
}

func isolatedDFSDir(root string) bool {
	info, err := os.Stat(filepath.Join(root, ".dfs"))
	if err != nil || !info.IsDir() {
		return false
	}
	if !git.IsIgnored(root, ".dfs/") {
		return false
	}
	tracked, ok := git.LsFilesZ(root, ".dfs")
	return ok && len(tracked) == 0
}

func pythonModulesInTree(root string) []string {
	pruneDFS := isolatedDFSDir(root)
	modules := make([]string, 0)
	var walk func(dir, prefix string)
	walk = func(dir, prefix string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			if entry.IsDir() {
				if prefix == "" && name == ".dfs" && pruneDFS {
					continue
				}
				if structure.SkipDir(name) {
					continue
				}
				walk(filepath.Join(dir, name), rel)
				continue
			}
			if !strings.HasSuffix(name, ".py") || !structure.IsPythonPath(rel) {
				continue
			}
			info, statErr := os.Stat(filepath.Join(dir, name))
			if statErr == nil && info.Mode().IsRegular() {
				modules = append(modules, rel)
			}
		}
	}
	walk(root, "")
	sort.Strings(modules)
	return modules
}

func runStructureAudit(root string) ([]Event, bool, error) {
	if _, err := loadStructureConfig(root); err != nil {
		return nil, false, err
	}
	modules := pythonModulesInTree(root)
	if len(modules) == 0 {
		return []Event{{Kind: EventSkip, Text: "structure: no Python modules found; native project tools must take over."}}, false, nil
	}
	reason, action := structure.UnavailableReason(len(modules))
	return []Event{{Kind: EventBlock, Text: reason}, {Kind: EventNext, Text: action}}, true, nil
}

func runStructureRatchetGuard(root string) ([]Event, bool, error) {
	data, ok := git.ShowFile(root, "HEAD:"+structure.ConfigRel)
	if !ok {
		return nil, false, fmt.Errorf("ratchet-guard: %s not present at HEAD; commit a baseline first", structure.ConfigRel)
	}
	committed, err := structure.ParseCommittedConfig(data)
	if err != nil {
		return nil, false, err
	}
	current, err := loadStructureConfig(root)
	if err != nil {
		return nil, false, err
	}
	raised := structure.CompareRatchet(committed, current)
	if len(raised) > 0 {
		events := []Event{{Kind: EventBlock, Text: "structure ratchet violated — allowed_* may only decrease:"}}
		for _, item := range raised {
			events = append(events, Event{Kind: EventFinding, Text: item})
		}
		return events, true, nil
	}
	return []Event{{Kind: EventPass, Text: fmt.Sprintf(
		"structure ratchet intact (%d classes, no tolerance increase vs HEAD)", len(structure.RatchetKeys),
	)}}, false, nil
}

func quotePy(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `'`, `\'`)
	return "'" + escaped + "'"
}

type snapshotData struct {
	config      []byte
	hasConfig   bool
	fileCount   int
	configError error
}

func readStructureSnapshot(root, sha string) (snapshotData, error) {
	entries, ok := git.LsTree(root, sha)
	if !ok {
		return snapshotData{}, fmt.Errorf("cannot read Git tree %s", sha)
	}
	selected := make([]git.TreeEntry, 0)
	oids := make([]string, 0)
	seenOID := map[string]bool{}
	for _, entry := range entries {
		if entry.Kind != "blob" {
			continue
		}
		if entry.Rel != structure.ConfigRel && !structure.IsPythonPath(entry.Rel) {
			continue
		}
		selected = append(selected, entry)
		if !seenOID[entry.OID] {
			seenOID[entry.OID] = true
			oids = append(oids, entry.OID)
		}
	}
	blobs, ok := git.CatFileBlobs(root, oids)
	if !ok {
		return snapshotData{}, fmt.Errorf("git cat-file failed while reading structure snapshot")
	}
	data := snapshotData{}
	for _, entry := range selected {
		if entry.Rel == structure.ConfigRel {
			if entry.Mode != "100644" && entry.Mode != "100755" {
				return snapshotData{}, fmt.Errorf("%s must be a regular file", structure.ConfigRel)
			}
			blob, present := blobs[entry.OID]
			if !present {
				return snapshotData{}, fmt.Errorf("structure snapshot is missing Git blob %s", entry.OID)
			}
			if !utf8.Valid(blob) {
				return snapshotData{}, fmt.Errorf("cannot decode %s as UTF-8", structure.ConfigRel)
			}
			data.config = blob
			data.hasConfig = true
			continue
		}
		if entry.Mode == "100644" || entry.Mode == "100755" {
			data.fileCount++
		}
	}
	return data, nil
}

func runStructureDelta(root, baseRef string) ([]Event, bool, error) {
	base, ok := git.ResolveCommit(root, baseRef)
	if !ok {
		return nil, false, fmt.Errorf("cannot resolve Git revision %s; fetch the required commit(s)", quotePy(baseRef))
	}
	head, ok := git.ResolveCommit(root, "HEAD")
	if !ok {
		return nil, false, fmt.Errorf("cannot resolve Git revision 'HEAD'; fetch the required commit(s)")
	}
	if !git.IsAncestor(root, base, head) {
		return nil, false, fmt.Errorf("structure base is not an available ancestor of HEAD; fetch history or use the PR merge base")
	}
	before, err := readStructureSnapshot(root, base)
	if err != nil {
		return nil, false, err
	}
	after, err := readStructureSnapshot(root, head)
	if err != nil {
		return nil, false, err
	}
	var basePolicy []byte
	if before.hasConfig {
		basePolicy = before.config
	}
	cfg, err := structure.ParseConfig(basePolicy)
	if err != nil {
		return nil, false, err
	}
	var headPolicy []byte
	if after.hasConfig {
		headPolicy = after.config
	}
	proposed, err := structure.ParseConfig(headPolicy)
	if err != nil {
		return nil, false, err
	}
	events := make([]Event, 0)
	if !structure.EqualConfig(proposed, cfg) {
		events = append(events, Event{Kind: EventNotice, Text: "structure policy changed in HEAD; this comparison uses the base policy. Review changes separately."})
	}
	count := after.fileCount
	if count == 0 {
		count = before.fileCount
	}
	if before.fileCount > 0 || after.fileCount > 0 {
		reason, action := structure.UnavailableReason(count)
		events = append(events, Event{Kind: EventBlock, Text: reason}, Event{Kind: EventNext, Text: action})
		return events, true, nil
	}
	baseShort := base
	if len(baseShort) > 12 {
		baseShort = baseShort[:12]
	}
	headShort := head
	if len(headShort) > 12 {
		headShort = headShort[:12]
	}
	events = append(events, Event{Kind: EventPass, Text: fmt.Sprintf(
		"structure delta (%s..%s): 0 Python module(s), no new findings", baseShort, headShort,
	)})
	return events, false, nil
}

func emitStructureBaseline(root string) Result {
	cfg, err := loadStructureConfig(root)
	if err != nil {
		return resultWithEvents(1, errorEvents(err.Error(), fixInputAction))
	}
	modules := pythonModulesInTree(root)
	if len(modules) > 0 {
		reason, action := structure.UnavailableReason(len(modules))
		return resultWithEvents(1, errorEvents(reason, action))
	}
	commit := git.HeadShortSHA(root)
	payload, err := structure.ZeroBaselinePayload(cfg, commit)
	if err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot encode %s: %v", structure.ConfigRel, err), fixInputAction))
	}
	path := filepath.Join(root, filepath.FromSlash(structure.ConfigRel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot create data directory: %v", err), fixInputAction))
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot write %s: %v", structure.ConfigRel, err), fixInputAction))
	}
	events := []Event{{Kind: EventBaseline, Text: fmt.Sprintf("wrote %s at commit %s:", structure.ConfigRel, commit)}}
	for _, key := range structure.RatchetKeys {
		events = append(events, Event{Kind: EventIndented, Text: key + " = 0"})
	}
	return resultWithEvents(0, events)
}

func EmitBaseline(options Options) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	if _, events, ok := loadCheckConfig(root); !ok {
		return resultWithEvents(1, events)
	}
	switch options.Only {
	case "structure":
		return emitStructureBaseline(root)
	case "", "hygiene":
		return emitHygieneBaseline(root)
	default:
		return resultWithEvents(1, errorEvents(
			fmt.Sprintf("--emit-baseline does not apply to step '%s'", options.Only), fixInputAction,
		))
	}
}

func PreCommit(options Options) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	cfg, events, ok := loadCheckConfig(root)
	if !ok {
		return resultWithEvents(1, events)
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
	if options.Only == "" || options.Only == "leak" {
		leakEvents, failed := runLeakStaged(root, allowlist, extra)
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
		hygieneEvents, failed, fatal := runHygieneAudit(root, true)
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
			Event{Kind: EventNext, Text: "fix the findings, `git add` the fix, and commit again."},
		)
		return resultWithEvents(1, events)
	}
	events = append(events, Event{Kind: EventPass, Text: "pre-commit: staged leak + hygiene + .dfs isolation clean."})
	return resultWithEvents(0, events)
}

func CI(options Options) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	cfg, events, ok := loadCheckConfig(root)
	if !ok {
		return resultWithEvents(1, events)
	}
	steps := []string{"hygiene", "structure", "map-status", "leak"}
	if options.Only != "" {
		steps = []string{options.Only}
	}
	failedNames := make([]string, 0)
	allEvents := make([]Event, 0)
	for _, name := range steps {
		stepEvents, failed := runCIStepProtected(name, root, cfg, options)
		allEvents = append(allEvents, stepEvents...)
		if failed {
			failedNames = append(failedNames, name)
		}
	}
	if len(failedNames) > 0 {
		allEvents = append(allEvents,
			Event{Kind: EventBlock, Text: "ci gate failed: " + strings.Join(failedNames, ", ")},
			Event{Kind: EventNext, Text: "fix the findings above; this is the same command CI runs."},
		)
		return resultWithEvents(1, allEvents)
	}
	allEvents = append(allEvents, Event{Kind: EventPass, Text: fmt.Sprintf("ci: %s clean.", strings.Join(steps, ", "))})
	return resultWithEvents(0, allEvents)
}

func runCIStepProtected(name, root string, cfg config.Config, options Options) (events []Event, failed bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			events = append(events, errorEvents(fmt.Sprintf("%s: internal error: %v", name, recovered), fixInputAction)...)
			failed = true
		}
	}()
	return runCIStep(name, root, cfg, options)
}

func runCIStep(name, root string, cfg config.Config, options Options) ([]Event, bool) {
	switch name {
	case "hygiene":
		events, failed, fatal := runHygieneAudit(root, false)
		if fatal != nil {
			return append(events, errorEvents(fatal.Error(), fixInputAction)...), true
		}
		if failed {
			events = append(events, Event{Kind: EventFail, Text: "step: hygiene"})
			return events, true
		}
		if options.RatchetGuard {
			guardEvents, guardFailed, guardFatal := runHygieneRatchetGuard(root)
			if guardFatal != nil {
				return append(events, errorEvents(guardFatal.Error(), fixInputAction)...), true
			}
			events = append(events, guardEvents...)
			if guardFailed {
				events = append(events, Event{Kind: EventFail, Text: "step: hygiene ratchet"})
				return events, true
			}
		}
		return events, false
	case "structure":
		var stepEvents []Event
		var failed bool
		var fatal error
		if options.StructureBase != nil {
			stepEvents, failed, fatal = runStructureDelta(root, *options.StructureBase)
		} else {
			stepEvents, failed, fatal = runStructureAudit(root)
		}
		if fatal != nil {
			return append(stepEvents, errorEvents(fatal.Error(), fixInputAction)...), true
		}
		events := stepEvents
		if failed {
			events = append(events, Event{Kind: EventFail, Text: "step: structure"})
			return events, true
		}
		if options.RatchetGuard {
			guardEvents, guardFailed, guardFatal := runStructureRatchetGuard(root)
			if guardFatal != nil {
				return append(events, errorEvents(guardFatal.Error(), fixInputAction)...), true
			}
			events = append(events, guardEvents...)
			if guardFailed {
				events = append(events, Event{Kind: EventFail, Text: "step: structure ratchet"})
				return events, true
			}
		}
		return events, false
	case "map-status":
		return runMapStatus(root, cfg)
	case "leak":
		allowlist, err := loadLeakAllowlist(root)
		if err != nil {
			return errorEvents("leak allowlist unreadable: "+err.Error(), fixInputAction), true
		}
		extra, err := leak.CompileExtraPatterns(cfg.LeakExtraPatterns)
		if err != nil {
			return errorEvents(err.Error(), fixInputAction), true
		}
		events, failed := runLeakTree(root, allowlist, extra)
		if failed {
			events = append(events, Event{Kind: EventFail, Text: "step: leak(tree)"})
			return events, true
		}
		return events, false
	default:
		return errorEvents("unknown check step: "+name, fixInputAction), true
	}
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
