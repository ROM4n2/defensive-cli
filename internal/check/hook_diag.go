package check

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

const maxHookDiagBytes = 8 * 1024

var (
	hookUpstreamRelRE = regexp.MustCompile(`(?m)^UPSTREAM_HOOK_REL="([^"]*)"`)
	hookUpstreamAbsRE = regexp.MustCompile(`(?m)^UPSTREAM_HOOK="([^"]*)"`)
)

// diagnoseOverlayHook performs a best-effort, non-blocking check on the active
// overlay pre-commit hook and records hook_upstream_anomaly when it detects a
// missing repo-relative upstream hook or a legacy cross-worktree absolute path.
func diagnoseOverlayHook(root, version string) {
	hooksPath := strings.TrimSpace(git.ConfigGet(root, "core.hooksPath"))
	if hooksPath == "" {
		return
	}
	hookDir := hooksPath
	if !filepath.IsAbs(hookDir) {
		hookDir = filepath.Join(root, filepath.FromSlash(hookDir))
	}
	hookFile := filepath.Join(hookDir, "pre-commit")
	data, err := readBoundedPrefix(hookFile, maxHookDiagBytes)
	if err != nil {
		return
	}
	text := string(data)
	if !strings.Contains(text, "# dfs-overlay-hook-version:") {
		return
	}
	upstreamRel := firstSubmatch(hookUpstreamRelRE, text)
	upstreamAbs := firstSubmatch(hookUpstreamAbsRE, text)
	if upstreamRel != "" {
		target := filepath.Join(root, filepath.FromSlash(upstreamRel))
		if info, statErr := os.Stat(target); statErr != nil || !info.Mode().IsRegular() {
			recordCheckEventForRootWithSeverity(
				root, storage.CLIEventSeverityWarn, storage.CLIEventHookUpstreamAnomaly, version,
				"missing repo-relative upstream hook: "+upstreamRel,
			)
		}
		return
	}
	if upstreamAbs == "" {
		return
	}
	info, statErr := os.Stat(filepath.FromSlash(upstreamAbs))
	if statErr != nil || !info.Mode().IsRegular() {
		recordCheckEventForRootWithSeverity(
			root, storage.CLIEventSeverityWarn, storage.CLIEventHookUpstreamAnomaly, version,
			"missing recorded upstream hook; re-run dfs-cli install",
		)
		return
	}
	if isCrossWorktreeRepoHook(root, upstreamAbs) {
		recordCheckEventForRootWithSeverity(
			root, storage.CLIEventSeverityWarn, storage.CLIEventHookUpstreamAnomaly, version,
			"legacy overlay hook pins another worktree path; re-run dfs-cli install",
		)
	}
}

func readBoundedPrefix(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	if info.Size() > limit {
		f, openErr := os.Open(path)
		if openErr != nil {
			return nil, openErr
		}
		defer f.Close()
		buf := make([]byte, limit)
		n, _ := f.Read(buf)
		return buf[:n], nil
	}
	return os.ReadFile(path)
}

func firstSubmatch(re *regexp.Regexp, text string) string {
	m := re.FindStringSubmatch(text)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func isCrossWorktreeRepoHook(root, absHook string) bool {
	slash := strings.ToLower(filepath.ToSlash(absHook))
	if !strings.Contains(slash, "/.githooks/") && !strings.Contains(slash, "/.husky/") {
		return false
	}
	absRoot, err1 := filepath.Abs(root)
	absTarget, err2 := filepath.Abs(filepath.FromSlash(absHook))
	if err1 != nil || err2 != nil {
		return false
	}
	if r, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = r
	}
	if t, err := filepath.EvalSymlinks(absTarget); err == nil {
		absTarget = t
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return true
	}
	return filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
