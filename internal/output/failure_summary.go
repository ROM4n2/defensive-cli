package output

import (
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	failureAnchorWindow = 14
	failureTailWindow   = 12
	failureHeadFallback = 6
)

var goBuildErrRE = regexp.MustCompile(`\.go:\d+(?::\d+)?:`)

func isFailureAnchor(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "--- FAIL: ") ||
		strings.HasPrefix(trimmed, "FAILED ") ||
		strings.HasPrefix(trimmed, "ERROR ") ||
		strings.Contains(trimmed, "=== FAILURES ===") ||
		strings.HasPrefix(trimmed, "Traceback (most recent call last):") ||
		strings.HasPrefix(trimmed, "AssertionError") {
		return true
	}
	return !strings.HasPrefix(line, "\t") && goBuildErrRE.MatchString(trimmed)
}

// printFailureSummary extracts the first buried failure anchor alongside the
// final summary lines within timeoutMaxBytes. Returns false when no anchor is
// found and output is within the byte budget so callers fall back to printTail.
func printFailureSummary(w io.Writer, lines []string, overBytes bool) bool {
	searchEnd := len(lines) - TailLines
	if overBytes || searchEnd < 0 {
		searchEnd = len(lines)
	}
	anchor := -1
	for i := 0; i < searchEnd; i++ {
		if isFailureAnchor(lines[i]) {
			anchor = i
			break
		}
	}
	var spans []lineSpan
	if anchor >= 0 {
		anchorEnd := anchor + 1
		for anchorEnd < min(anchor+failureAnchorWindow, len(lines)) {
			if anchorEnd-anchor >= 6 && strings.TrimSpace(lines[anchorEnd]) == "" {
				break
			}
			anchorEnd++
		}
		spans = append(spans, lineSpan{anchor, anchorEnd})
	} else if overBytes {
		headEnd := min(failureHeadFallback, len(lines))
		spans = append(spans, lineSpan{0, headEnd})
	} else {
		return false
	}
	tailStart := max(len(lines)-failureTailWindow, spans[len(spans)-1].end)
	if tailStart < len(lines) {
		spans = append(spans, lineSpan{tailStart, len(lines)})
	}
	renderBoundedSpans(w, lines, spans)
	return true
}

func renderBoundedSpans(w io.Writer, lines []string, spans []lineSpan) {
	cursor := 0
	written := 0
	emit := func(line string) bool {
		if written+len(line)+1 > timeoutMaxBytes {
			return false
		}
		fmt.Fprintln(w, line)
		written += len(line) + 1
		return true
	}
	for _, span := range spans {
		if span.start > cursor {
			kind := "intermediate"
			if cursor == 0 {
				kind = "earlier"
			}
			if !emit(fmt.Sprintf("... (%d %s line(s) omitted)", span.start-cursor, kind)) {
				return
			}
		}
		for _, line := range lines[span.start:span.end] {
			if !emit(boundedTimeoutLine(line)) {
				return
			}
		}
		cursor = span.end
	}
}

// RunLogNotice prints a one-line pointer to the spilled failure log (or reports
// why it could not be saved) without altering the stderr [BLOCK]/[NEXT] contract.
func RunLogNotice(w io.Writer, path string, truncated bool, redacted int, writeErr string) {
	if writeErr != "" {
		NoteLine(w, fmt.Sprintf("full output not saved (%s)", writeErr))
		return
	}
	notes := make([]string, 0, 2)
	if truncated {
		notes = append(notes, "truncated to 1 MiB")
	}
	if redacted > 0 {
		notes = append(notes, fmt.Sprintf("%d sensitive line(s) redacted", redacted))
	}
	suffix := ""
	if len(notes) > 0 {
		suffix = "; " + strings.Join(notes, ", ")
	}
	NoteLine(w, fmt.Sprintf("full output saved: %s (read on demand; do not re-run%s)", filepath.ToSlash(path), suffix))
}
