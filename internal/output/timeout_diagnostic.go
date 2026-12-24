package output

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	timeoutDiagnosticLines = 30
	timeoutHeaderLines     = 8
	timeoutStackLines      = 12
	timeoutSummaryLines    = 6
	timeoutLineBytes       = 128
	timeoutMaxBytes        = 4096
)

// FailureTail preserves a long Go test timeout's reason, active test names
// and, when identifiable, the relevant stack frame. The other output contracts
// are unchanged. The 30-line/128-byte limits bound this excerpt to <4 KiB,
// including omission notices, without a model-specific tokenizer.
func FailureTail(w io.Writer, text string) {
	lines := outputLines(text)
	if len(lines) > timeoutDiagnosticLines || len(text) > timeoutMaxBytes {
		for i := len(lines) - 1; i >= 0; i-- {
			if strings.HasPrefix(lines[i], "panic: test timed out after ") {
				printTimeoutDiagnostic(w, lines, i)
				return
			}
		}
	}
	if len(lines) > TailLines || len(text) > timeoutMaxBytes {
		if printFailureSummary(w, lines, len(text) > timeoutMaxBytes) {
			return
		}
	}
	printTail(w, lines)
}

type lineSpan struct {
	start, end int
}

func printTimeoutDiagnostic(w io.Writer, lines []string, start int) {
	headerEnd := start + 1
	for headerEnd < min(start+timeoutHeaderLines, len(lines)) &&
		strings.TrimSpace(lines[headerEnd]) != "" &&
		!strings.HasPrefix(lines[headerEnd], "goroutine ") {
		headerEnd++
	}
	spans := []lineSpan{{start, headerEnd}}
	remaining := timeoutDiagnosticLines - (headerEnd - start)
	// A real test-frame match is better than the final unrelated goroutine.
	// If no match is reliable, keep the original tail rather than guessing.
	if stack, ok := activeTestStack(lines, start, headerEnd); ok {
		spans = append(spans, stack)
		// Once the active test's stack is present, do not spend the rest
		// of the budget on unrelated goroutines; retain only the ending.
		remaining = min(remaining-(stack.end-stack.start), timeoutSummaryLines)
	}
	tailStart := max(len(lines)-remaining, spans[len(spans)-1].end)
	spans = append(spans, lineSpan{tailStart, len(lines)})
	cursor := 0
	for _, span := range spans {
		if span.start > cursor {
			kind := "intermediate"
			if cursor == 0 {
				kind = "earlier"
			}
			fmt.Fprintf(w, "... (%d %s line(s) omitted)\n", span.start-cursor, kind)
		}
		for _, line := range lines[span.start:span.end] {
			fmt.Fprintln(w, boundedTimeoutLine(line))
		}
		cursor = span.end
	}
}

// activeTestStack matches a function from the runtime's own running-tests
// list, not arbitrary repeated worker or "created by" frames. Subtests can
// lack a named parent frame; in that case the caller uses the tail fallback.
func activeTestStack(lines []string, start, headerEnd int) (lineSpan, bool) {
	var names []string
	inTests := false
	for _, line := range lines[start+1 : headerEnd] {
		line = strings.TrimSpace(line)
		if line == "running tests:" {
			inTests = true
			continue
		}
		name, _, ok := strings.Cut(line, " (")
		if inTests && ok && name != "" {
			name, _, _ = strings.Cut(name, "/")
			names = append(names, name)
		}
	}
	blockStart := -1
	for i := headerEnd; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, "panic: test timed out after ") {
			break
		}
		if strings.HasPrefix(line, "goroutine ") {
			blockStart = i
			continue
		}
		if strings.TrimSpace(line) == "" {
			blockStart = -1
		}
		if blockStart < 0 || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "created by ") {
			continue
		}
		fn, _, ok := strings.Cut(line, "(")
		if !ok {
			continue
		}
		for _, name := range names {
			if !strings.HasSuffix(fn, "."+name) {
				continue
			}
			from := max(blockStart, i-4)
			end := i + 1
			for end < min(from+timeoutStackLines, len(lines)) && strings.TrimSpace(lines[end]) != "" &&
				!strings.HasPrefix(lines[end], "goroutine ") {
				end++
			}
			return lineSpan{from, end}, true
		}
	}
	return lineSpan{}, false
}

func boundedTimeoutLine(line string) string {
	if len(line) <= timeoutLineBytes {
		return line
	}
	const marker = "..."
	left := (timeoutLineBytes - len(marker)) / 2
	right := len(line) - (timeoutLineBytes - len(marker) - left)
	for left > 0 && !utf8.RuneStart(line[left]) {
		left--
	}
	for right < len(line) && !utf8.RuneStart(line[right]) {
		right++
	}
	return line[:left] + marker + line[right:]
}
