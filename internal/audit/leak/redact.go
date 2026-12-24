package leak

import (
	"fmt"
	"regexp"
	"strings"
)

var displayANSI = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// RedactSecrets replaces recognized sensitive lines and entire PEM private-key
// blocks with placeholders, preserving normal diagnostics outside those blocks.
// An unclosed block stays redacted through the end of the captured output.
func RedactSecrets(text string, extra []*regexp.Regexp) (string, int) {
	if text == "" {
		return "", 0
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")
	redacted := 0
	var pendingEnd string
	for i, line := range lines {
		if pendingEnd != "" && line == "" {
			continue // Preserve blank lines and a trailing newline inside the block.
		}
		safe, next, matched := redactLine(line, pendingEnd, extra)
		pendingEnd = next
		if matched {
			lines[i] = safe
			redacted++
		}
	}
	return strings.Join(lines, "\n"), redacted
}

// pemLine tracks the exact matching footer, including another key beginning
// on the same line as the previous footer. Mismatched or missing footers never
// expose subsequent body lines.
func pemLine(line, pendingEnd string) (bool, string) {
	redact := pendingEnd != ""
	for {
		if pendingEnd != "" {
			end := strings.Index(line, pendingEnd)
			if end < 0 {
				return true, pendingEnd
			}
			line = line[end+len(pendingEnd):]
			pendingEnd = ""
		}
		if !strings.Contains(line, "-----BEGIN ") {
			return redact, ""
		}
		begin := pemPrivateKeyBegin.FindStringIndex(line)
		if begin == nil {
			return redact, ""
		}
		redact = true
		pendingEnd = strings.Replace(line[begin[0]:begin[1]], "BEGIN", "END", 1)
		line = line[begin[1]:]
	}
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

// Match both original and display text so ANSI formatting cannot hide a key
// from redaction and subsequently disappear in the heartbeat renderer.
func redactLine(line, pendingEnd string, extra []*regexp.Regexp) (string, string, bool) {
	visible := displayANSI.ReplaceAllString(line, "")
	pem, next := pemLine(visible, pendingEnd)
	label, matched := "PEM private key", pem
	if !pem {
		label, matched = matchSecretLine(line, extra)
		if !matched && visible != line {
			label, matched = matchSecretLine(visible, extra)
		}
	}
	if matched {
		return fmt.Sprintf("[REDACTED: %s]", label), next, true
	}
	return line, next, false
}
