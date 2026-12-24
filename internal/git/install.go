package git

import (
	"path/filepath"
	"strings"
)

// SetHooksPath sets local core.hooksPath and records the previous value when present.
func SetHooksPath(target, value, backupKey, previous string) error {
	if previous != "" {
		_, _, _ = run(target, nil, "config", "--local", backupKey, previous)
	} else {
		_, _, _ = run(target, nil, "config", "--local", "--unset", backupKey)
	}
	_, errOut, err := run(target, nil, "config", "--local", "core.hooksPath", value)
	if err != nil {
		detail := strings.Join(strings.Fields(string(errOut)), " ")
		if detail == "" {
			detail = err.Error()
		}
		return &Error{Op: "setting core.hooksPath", Detail: detail}
	}
	return nil
}

// GitPath resolves a path inside the Git directory via `git rev-parse --git-path`.
func GitPath(target, rel string) (string, bool) {
	out, _, err := run(target, nil, "rev-parse", "--git-path", rel)
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(string(out))
	if value == "" {
		return "", false
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(target, value)
	}
	return value, true
}

// CurrentBranch returns the checked-out branch name, or "" on detached HEAD / non-repo.
func CurrentBranch(target string) string {
	out, _, err := run(target, nil, "branch", "--show-current")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// DetachedLabel is the branch label used when HEAD is detached or the repository is unreadable.
const DetachedLabel = "DETACHED"

// BranchLabel returns the current branch name or DetachedLabel.
func BranchLabel(target string) string {
	if branch := CurrentBranch(target); branch != "" {
		return branch
	}
	return DetachedLabel
}

func isDetachedLabel(value string) bool {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "DETACHED", "HEAD", "(DETACHED)":
		return true
	}
	return false
}

// BranchLabelsMatch compares branch labels, treating detached-HEAD synonyms as equal.
func BranchLabelsMatch(left, right string) bool {
	if strings.TrimSpace(left) == strings.TrimSpace(right) {
		return true
	}
	return isDetachedLabel(left) && isDetachedLabel(right)
}

// IsTracked reports whether rel is tracked in the Git index.
func IsTracked(target, rel string) bool {
	_, _, err := run(target, nil, "ls-files", "--error-unmatch", "--", rel)
	return err == nil
}
