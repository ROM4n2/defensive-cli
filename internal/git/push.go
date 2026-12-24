package git

import "strings"

// RevList runs `git rev-list <revArgs...>` and returns non-empty commit SHAs in Git order.
func RevList(target string, revArgs ...string) ([]string, bool) {
	args := append([]string{"rev-list"}, revArgs...)
	out, _, err := run(target, nil, args...)
	if err != nil {
		return nil, false
	}
	return nonEmptyGitLines(out), true
}

// CommitMessagesBatch runs one batched `git log` over shas with @@C@@/@@E@@ delimiters.
func CommitMessagesBatch(target string, shas []string) (string, bool) {
	if len(shas) == 0 {
		return "", false
	}
	args := append([]string{"log", "--no-walk=unsorted", "--format=@@C@@%H%n%B@@E@@"}, shas...)
	out, _, err := run(target, nil, args...)
	if err != nil {
		return "", false
	}
	return strings.ToValidUTF8(string(out), "�"), true
}

// CommitDiffZeroContext returns `git show` patch text with zero context lines and no rename detection.
func CommitDiffZeroContext(target, sha string) (string, bool) {
	out, _, err := run(target, nil, "show", "--no-color", "--format=", "--unified=0", "--no-renames", sha)
	if err != nil {
		return "", false
	}
	return strings.ToValidUTF8(string(out), "�"), true
}

// ParentHasLiteralLine reports whether content already existed verbatim in sha's parent tree.
func ParentHasLiteralLine(target, sha, content string) bool {
	if _, _, err := run(target, nil, "rev-parse", "-q", "--verify", sha+"^"); err != nil {
		return false
	}
	_, _, err := run(target, nil, "grep", "-qF", "-e", content, sha+"^")
	return err == nil
}

func nonEmptyGitLines(raw []byte) []string {
	lines := strings.Split(strings.ToValidUTF8(string(raw), "�"), "\n")
	items := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			items = append(items, trimmed)
		}
	}
	return items
}
