// Package handoff orchestrates session handoff rotation and verification
// against Git facts. It is decoupled from execution receipts and ledgers.
package handoff

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

const (
	HandoffRel     = ".dfs/handoff.md"
	HandoffPrevRel = ".dfs/handoff.prev.md"
)

var (
	frontmatterRE = regexp.MustCompile(`(?s)^---\n(.*?)\n---(?:\n|$)`)
	nowTime       = time.Now
)

type Options struct {
	ExplicitCwd string
	Target      string
}

type RotateResult struct {
	ExitCode  int
	HeadSHA   string
	Branch    string
	UpdatedAt string
	Rotated   bool
	PrevPath  *string
	Reason    string
	Action    string
}

type VerifyResult struct {
	ExitCode int
	Pass     string
	Reason   string
	Action   string
	Issues   []string
}

func resolveRoot(options Options) (string, bool) {
	var raw string
	switch {
	case options.Target == "":
		raw = "."
	case options.Target != ".":
		raw = options.Target
	case options.ExplicitCwd != "":
		raw = options.ExplicitCwd
	default:
		raw = "."
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", false
	}
	resolved := abs
	if evaluated, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		resolved = evaluated
	}
	info, statErr := os.Stat(resolved)
	if statErr != nil || !info.IsDir() {
		return "", false
	}
	toplevel, ok := git.Toplevel(resolved)
	if !ok {
		return "", false
	}
	return toplevel, true
}

// Rotate moves `.dfs/handoff.md` to `.dfs/handoff.prev.md` and scaffolds a fresh header.
func Rotate(options Options) RotateResult {
	root, ok := resolveRoot(options)
	if !ok {
		return RotateResult{
			ExitCode: 1,
			Reason:   "handoff rotate: requires a valid git repository.",
			Action:   "run it from the repository root (or pass --target).",
		}
	}
	sha, hasSHA := git.HeadFullSHA(root)
	if !hasSHA {
		sha = "none"
	}
	branch := git.CurrentBranch(root)
	if branch == "" {
		branch = "detached"
	}
	handoffPath := filepath.Join(root, filepath.FromSlash(HandoffRel))
	prevPath := filepath.Join(root, filepath.FromSlash(HandoffPrevRel))
	if err := os.MkdirAll(filepath.Dir(handoffPath), 0o755); err != nil {
		return rotateFailure(err)
	}
	rotated := false
	if info, statErr := os.Stat(handoffPath); statErr == nil && info.Mode().IsRegular() {
		body, readErr := os.ReadFile(handoffPath)
		if readErr != nil {
			return rotateFailure(readErr)
		}
		if err := fsio.AtomicReplace(prevPath, body); err != nil {
			return rotateFailure(err)
		}
		if err := os.Remove(handoffPath); err != nil {
			return rotateFailure(err)
		}
		rotated = true
	}
	updatedAt := nowTime().Format(time.RFC3339)
	header := fmt.Sprintf("---\nhead_sha: %s\nbranch: %s\nupdated_at: %s\n---\n", sha, branch, updatedAt)
	if err := fsio.AtomicReplace(handoffPath, []byte(header)); err != nil {
		return rotateFailure(err)
	}
	result := RotateResult{ExitCode: 0, HeadSHA: sha, Branch: branch, UpdatedAt: updatedAt, Rotated: rotated}
	if rotated {
		value := HandoffPrevRel
		result.PrevPath = &value
	}
	return result
}

func rotateFailure(err error) RotateResult {
	return RotateResult{
		ExitCode: 1,
		Reason:   "handoff rotate: " + err.Error(),
		Action:   "fix the repository state above, then re-run `dfs-cli handoff rotate`.",
	}
}

// Verify checks that `.dfs/handoff.md` exists, stays untracked and ignored, and
// matches live HEAD and branch facts.
func Verify(options Options) VerifyResult {
	root, ok := resolveRoot(options)
	if !ok {
		return VerifyResult{
			ExitCode: 1,
			Reason:   "handoff verify: requires a valid git repository.",
			Action:   "run it from the repository root (or pass --target).",
		}
	}
	handoffPath := filepath.Join(root, filepath.FromSlash(HandoffRel))
	if info, statErr := os.Stat(handoffPath); statErr != nil || !info.Mode().IsRegular() {
		return missingHandoff()
	}
	issues := make([]string, 0, 4)
	if git.IsTracked(root, HandoffRel) {
		issues = append(issues, HandoffRel+" is tracked by git (must stay in the Private Zone)")
	}
	if !git.IsIgnored(root, HandoffRel) {
		issues = append(issues, HandoffRel+" is not ignored by git (add .dfs/ to .git/info/exclude)")
	}
	body, readErr := os.ReadFile(handoffPath)
	if readErr != nil {
		return missingHandoff()
	}
	fields := parseFrontmatter(strings.ToValidUTF8(string(body), "\uFFFD"))
	expectedSHA := "none"
	if sha, hasSHA := git.HeadFullSHA(root); hasSHA {
		expectedSHA = sha
	}
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	liveBranch := git.BranchLabel(root)
	actualSHA := strings.ToLower(strings.TrimSpace(fields["head_sha"]))
	actualBranch := strings.TrimSpace(fields["branch"])
	if actualSHA == "" {
		issues = append(issues, "missing 'head_sha' in frontmatter")
	} else if expectedSHA != "none" && !strings.HasPrefix(expectedSHA, actualSHA) && actualSHA != expectedSHA {
		issues = append(issues, fmt.Sprintf("head_sha mismatch: handoff=%s live=%s", actualSHA, expectedSHA))
	}
	if actualBranch == "" {
		issues = append(issues, "missing 'branch' in frontmatter")
	} else if !git.BranchLabelsMatch(actualBranch, liveBranch) {
		issues = append(issues, fmt.Sprintf("branch mismatch: handoff=%s live=%s", actualBranch, liveBranch))
	}
	if len(issues) > 0 {
		return VerifyResult{
			ExitCode: 1,
			Reason:   fmt.Sprintf("handoff verify: %d issue(s):", len(issues)),
			Action:   "run `dfs-cli handoff rotate` and re-author the live handoff.",
			Issues:   issues,
		}
	}
	short := actualSHA
	if len(short) > 10 {
		short = short[:10]
	}
	return VerifyResult{
		ExitCode: 0,
		Pass: fmt.Sprintf(
			"handoff verify: %s (head_sha=%s, branch=%s, ignored=true).",
			HandoffRel, short, actualBranch,
		),
	}
}

func missingHandoff() VerifyResult {
	return VerifyResult{
		ExitCode: 1,
		Reason:   "handoff verify: missing " + HandoffRel + ".",
		Action:   "run `dfs-cli handoff rotate` to scaffold it.",
	}
}

func parseFrontmatter(text string) map[string]string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	match := frontmatterRE.FindStringSubmatch(normalized)
	if match == nil {
		return map[string]string{}
	}
	fields := map[string]string{}
	for _, line := range pySplitLines(match[1]) {
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		value = strings.Trim(value, "\"")
		value = strings.Trim(value, "'")
		fields[key] = value
	}
	return fields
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
