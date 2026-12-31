// Package install orchestrates the overlay pre-commit hook, local Git config
// mounts and optional thin project-local agent adapters. It never vendors
// gate scripts into the repository worktree.
package install

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

const (
	hookDirName        = "dfs-hooks"
	hooksPathBackupKey = "dfs.hooksPathBackup"
	attributesPin      = ".githooks/** text eol=lf"
	legacyStopCommand  = "dfs-cli check --mode stop"
	stopHookCommand    = legacyStopCommand + " --claude-hook"
	piExtension        = ".pi/extensions/dfs-cli.ts"
)

var (
	upstreamCandidates = []string{".githooks", ".husky"}
	forwardedHooks     = []string{
		"pre-push", "commit-msg", "prepare-commit-msg", "post-checkout",
		"post-merge", "post-rewrite", "pre-rebase",
	}
	dfsScaffoldMarkers = []string{"repo-hook-version", "repo-gate-version"}
	privateExcludes    = []string{".dfs/", ".worktrees/"}
)

//go:embed templates/pre-commit-overlay.sh
var hookTemplate []byte

const stopHookSnippet = `{
  "hooks": {
    "Stop": [
      {
        "matcher": "",
        "hooks": [
          {"type": "command", "command": "` + stopHookCommand + `"}
        ]
      }
    ]
  }
}
`

// EventKind mirrors the old [OK]/[DRY]/[NOTE] progress lines; rendering stays in cli.
type EventKind int

const (
	EventOK EventKind = iota
	EventDry
	EventNote
)

type Event struct {
	Kind EventKind
	Text string
}

type Options struct {
	Agent     string
	DryRun    bool
	PrintOnly bool
}

type Result struct {
	ExitCode int
	Events   []Event
	Raw      string
	Reason   string
	Action   string
}

type installer struct {
	root     string
	toplevel string
	gdir     string
	dryRun   bool
	events   []Event
}

func (in *installer) add(kind EventKind, text string) {
	in.events = append(in.events, Event{Kind: kind, Text: text})
}

func failure(err error, events []Event) Result {
	return Result{
		ExitCode: 1,
		Events:   events,
		Reason:   "install: " + err.Error(),
		Action:   "fix the repository state above, then re-run `dfs-cli install`.",
	}
}

// Install mounts the overlay pre-commit hook and optionally the agent Stop hook.
func Install(root string, options Options) Result {
	agent := options.Agent
	if agent == "" {
		agent = "none"
	}
	if options.PrintOnly {
		if agent == "pi" {
			return Result{Raw: string(piExtensionBody())}
		}
		return Result{Raw: stopHookSnippet}
	}
	repoRoot, ok := git.Toplevel(root)
	if !ok {
		return failure(fmt.Errorf("%s is not a Git repository", root), nil)
	}
	if agent == "pi" {
		root = repoRoot
	}
	gdir, ok := git.Dir(root)
	if !ok {
		return failure(fmt.Errorf("cannot resolve the Git directory for %s", root), nil)
	}
	var piTarget string
	if agent == "pi" {
		target, err := piExtensionTarget(root)
		if err != nil {
			return failure(err, nil)
		}
		piTarget = target
	}

	in := &installer{root: root, toplevel: repoRoot, gdir: gdir, dryRun: options.DryRun}
	hooksPath, err := in.writeOverlayHook()
	if err != nil {
		return failure(err, in.events)
	}
	if err := in.mirrorExtraHooks(); err != nil {
		return failure(err, in.events)
	}
	if err := in.applyGitConfig(hooksPath); err != nil {
		return failure(err, in.events)
	}
	if piTarget != "" {
		if err := in.installPiExtension(piTarget); err != nil {
			return failure(err, in.events)
		}
	} else if agent == "claude" {
		if err := in.installClaudeStopHook(); err != nil {
			return failure(err, in.events)
		}
	}
	result := Result{ExitCode: 0, Events: in.events}
	if agent == "none" {
		in.add(EventNote, "Agent Stop hook (add to .claude/settings.json, or re-run with --agent claude):")
		result.Events = in.events
		result.Raw = stopHookSnippet
	}
	return result
}

func (in *installer) writeOverlayHook() (string, error) {
	upstream := detectUpstream(in.toplevel, in.gdir)
	upstreamRel, upstreamAbs := classifyHookTarget(in.toplevel, upstream)
	hookPath := filepath.Join(in.gdir, hookDirName, "pre-commit")
	hooksPath := hookDirPosix(in.root, in.gdir)
	upstreamLabel := upstreamRel
	if upstreamLabel == "" {
		upstreamLabel = upstreamAbs
	}
	if upstreamLabel == "" {
		upstreamLabel = "none"
	}
	if in.dryRun {
		in.add(EventDry, fmt.Sprintf("would write %s (upstream=%s)", posix(hookPath), upstreamLabel))
		return hooksPath, nil
	}
	body := renderHook(hookTemplate, upstreamRel, upstreamAbs, resolveCLIBin())
	if err := fsio.AtomicReplace(hookPath, body); err != nil {
		return "", err
	}
	_ = os.Chmod(hookPath, 0o755)
	in.add(EventOK, fmt.Sprintf("installed %s (upstream=%s)", posix(hookPath), upstreamLabel))
	return hooksPath, nil
}

func (in *installer) mirrorExtraHooks() error {
	source := filepath.Join(in.toplevel, ".githooks")
	info, err := os.Stat(source)
	if err != nil || !info.IsDir() {
		return nil
	}
	for _, name := range forwardedHooks {
		hook := filepath.Join(source, name)
		if !isRegularFile(hook) || isDfsScaffold(hook) {
			continue
		}
		if in.dryRun {
			in.add(EventOK, "would forward .githooks/"+name)
			continue
		}
		rel, abs := classifyHookTarget(in.toplevel, hook)
		target := filepath.Join(in.gdir, hookDirName, name)
		var body string
		if rel != "" {
			body = "#!/usr/bin/env sh\n# dfs overlay forwarder\nREPO_TOP=\"$(git rev-parse --show-toplevel 2>/dev/null || pwd)\"\nTARGET=\"$REPO_TOP/" + rel + "\"\nif [ -x \"$TARGET\" ]; then\n    exec \"$TARGET\" \"$@\"\nelse\n    exec sh \"$TARGET\" \"$@\"\nfi\n"
		} else {
			body = "#!/usr/bin/env sh\n# dfs overlay forwarder\nTARGET=\"" + abs + "\"\nif [ -x \"$TARGET\" ]; then\n    exec \"$TARGET\" \"$@\"\nelse\n    exec sh \"$TARGET\" \"$@\"\nfi\n"
		}
		if err := fsio.AtomicReplace(target, []byte(body)); err != nil {
			return err
		}
		_ = os.Chmod(target, 0o755)
		in.add(EventOK, "forwarding .githooks/"+name)
	}
	return nil
}

func (in *installer) applyGitConfig(hooksPath string) error {
	excludePath := filepath.Join(in.gdir, "info", "exclude")
	if resolved, ok := git.GitPath(in.root, "info/exclude"); ok {
		excludePath = resolved
	}
	excludeNote, err := ensureLines(
		excludePath,
		privateExcludes,
		"# Local private runtime state (never tracked)",
		in.dryRun,
		"private exclude",
	)
	if err != nil {
		return err
	}
	in.add(EventOK, excludeNote)
	attributesPath := filepath.Join(in.gdir, "info", "attributes")
	if resolved, ok := git.GitPath(in.root, "info/attributes"); ok {
		attributesPath = resolved
	}
	attributesNote, err := ensureLines(
		attributesPath,
		[]string{attributesPin},
		"# Deterministic LF line endings for hooks and shell scripts",
		in.dryRun,
		"LF pin",
	)
	if err != nil {
		return err
	}
	in.add(EventOK, attributesNote)

	current := git.ConfigGet(in.root, "core.hooksPath")
	currentLabel := current
	if currentLabel == "" {
		currentLabel = "(unset)"
	}
	switch {
	case current == hooksPath:
		in.add(EventOK, fmt.Sprintf("core.hooksPath already %s", hooksPath))
	case in.dryRun:
		in.add(EventDry, fmt.Sprintf("would set core.hooksPath: %s -> %s", currentLabel, hooksPath))
	default:
		if err := git.SetHooksPath(in.root, hooksPath, hooksPathBackupKey, current); err != nil {
			return err
		}
		in.add(EventOK, fmt.Sprintf("core.hooksPath: %s -> %s", currentLabel, hooksPath))
	}
	return nil
}

func ensureLines(path string, wanted []string, header string, dryRun bool, noun string) (string, error) {
	var existing []string
	if info, statErr := os.Stat(path); statErr == nil && info.Mode().IsRegular() {
		body, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		existing = pySplitLines(strings.ToValidUTF8(string(body), "\uFFFD"))
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return "", statErr
	}
	present := make(map[string]bool, len(existing))
	for _, line := range existing {
		present[line] = true
	}
	missing := make([]string, 0, len(wanted))
	for _, line := range wanted {
		if !present[line] {
			missing = append(missing, line)
		}
	}
	name := filepath.Base(path)
	if len(missing) == 0 {
		return fmt.Sprintf("%s already carries all %d %s(s)", name, len(wanted), noun), nil
	}
	prefix := ""
	if len(existing) > 0 {
		prefix = "\n"
	}
	body := prefix + header + "\n" + strings.Join(missing, "\n") + "\n"
	if dryRun {
		return fmt.Sprintf("would append %d %s(s) to %s", len(missing), noun, name), nil
	}
	if err := fsio.AppendText(path, body); err != nil {
		return "", err
	}
	return fmt.Sprintf("added %d %s(s) to %s", len(missing), noun, name), nil
}

func pySplitLines(text string) []string {
	if text == "" {
		return nil
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	parts := strings.Split(normalized, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func hookDirPosix(root, gdir string) string {
	hookDir := filepath.Join(gdir, hookDirName)
	rel, err := filepath.Rel(root, hookDir)
	if err == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return posix(hookDir)
}
