package leak

import (
	"regexp"
	"strconv"
	"strings"
)

// ScanPushCommitMessages scans preformatted `git log --format=@@C@@%H%n%B@@E@@` output.
// Pure rule evaluation: callers supply Git output and the shared Allowlist/patterns.
func ScanPushCommitMessages(logOutput string, allowlist Allowlist, extra []*regexp.Regexp) []Finding {
	hits := make([]Finding, 0)
	curSHA := ""
	for _, line := range splitLines(logOutput) {
		if strings.HasPrefix(line, "@@C@@") {
			curSHA = strings.TrimSpace(line[len("@@C@@"):])
			continue
		}
		if line == "@@E@@" {
			curSHA = ""
			continue
		}
		if curSHA == "" {
			continue
		}
		if tag, label, ok := scanTextLine(line, allowlist, extra); ok {
			hits = append(hits, Finding{Tag: tag, Rel: "commit:" + shortSHA(curSHA), Detail: label})
		}
	}
	return hits
}

// ScanPushCommitDiff scans unified=0 `git show` output for one commit.
// parentHasLine is an injected move-exemption predicate (nil disables exemption).
func ScanPushCommitDiff(
	diff string,
	sha string,
	allowlist Allowlist,
	extra []*regexp.Regexp,
	parentHasLine func(content string) bool,
) []Finding {
	hits := make([]Finding, 0)
	short := shortSHA(sha)
	curFile := ""
	lineno := 0
	checkedPaths := make(map[string]bool)

	for _, raw := range splitLines(diff) {
		switch {
		case raw == "+++ /dev/null":
			curFile = ""
			continue
		case strings.HasPrefix(raw, "+++ b/"):
			curFile = raw[len("+++ b/"):]
			if !checkedPaths[curFile] && !allowlist.PathExempt(curFile) {
				checkedPaths[curFile] = true
				if IsPrivatePath(curFile) {
					hits = append(hits, Finding{Tag: "PRIVATE", Rel: short + ":" + curFile, Detail: "private path in commit"})
				} else if IsSensitiveFilename(curFile) {
					hits = append(hits, Finding{Tag: "NAME", Rel: short + ":" + curFile, Detail: "sensitive filename in commit"})
				}
			}
			continue
		case strings.HasPrefix(raw, "@@"):
			lineno = hunkStartLine(raw)
			continue
		case strings.HasPrefix(raw, "+") && !strings.HasPrefix(raw, "+++"):
			content := raw[1:]
			if curFile != "" && !allowlist.PathExempt(curFile) {
				if tag, label, ok := scanTextLine(content, allowlist, extra); ok {
					if parentHasLine == nil || !parentHasLine(content) {
						hits = append(hits, Finding{Tag: tag, Rel: short + ":" + curFile, Line: lineno, Detail: label})
					}
				}
			}
			lineno++
		}
	}
	return hits
}

func hunkStartLine(raw string) int {
	_, afterPlus, ok := strings.Cut(raw, "+")
	if !ok {
		return 0
	}
	field := strings.SplitN(afterPlus, " ", 2)[0]
	num := strings.SplitN(field, ",", 2)[0]
	for _, ch := range num {
		if ch < '0' || ch > '9' {
			return 0
		}
	}
	parsed, err := strconv.Atoi(num)
	if err != nil {
		return 0
	}
	return parsed
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
