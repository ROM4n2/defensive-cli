package leak

import (
	"fmt"
	"regexp"
	"strings"
)

// RedactSecrets replaces lines matching secretPatterns or extra regexes with a
// placeholder while preserving local file paths and normal stack frames so
// private run logs remain debuggable.
func RedactSecrets(text string, extra []*regexp.Regexp) (string, int) {
	if text == "" {
		return "", 0
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")
	redacted := 0
	for i, line := range lines {
		if label, ok := matchSecretLine(line, extra); ok {
			lines[i] = fmt.Sprintf("[REDACTED: %s]", label)
			redacted++
		}
	}
	return strings.Join(lines, "\n"), redacted
}

func matchSecretLine(line string, extra []*regexp.Regexp) (string, bool) {
	for _, pattern := range secretPatterns {
		if pattern.re.MatchString(line) {
			return pattern.label, true
		}
	}
	for _, pattern := range extra {
		if pattern.MatchString(line) {
			return "custom secret pattern", true
		}
	}
	return "", false
}
