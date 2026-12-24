package leak

import (
	"regexp"
	"strings"
)

// Preview incrementally redacts a single stream before it is excerpted.
// Keep complete line boundaries, including across reads. Oversize lines
// cannot safely establish PEM state, so withhold the rest of that stream.
const previewLineLimit = 16 * 1024

type Preview struct {
	extra      []*regexp.Regexp
	partial    string
	last       string
	pendingEnd string
	withheld   bool
}

func NewPreview(extra []*regexp.Regexp) *Preview {
	return &Preview{extra: extra}
}

// Write returns the safe latest preview after consuming an ordered chunk.
// The caller serializes calls; no raw partial output is retained past the cap.
func (p *Preview) Write(chunk string) string {
	if p.withheld {
		return "[NOTE] output withheld: oversized line"
	}
	for len(chunk) > 0 {
		index := strings.IndexAny(chunk, "\r\n")
		segment := chunk
		if index >= 0 {
			segment = chunk[:index]
		}
		if len(segment) > previewLineLimit-len(p.partial) {
			p.withheld = true
			p.partial = ""
			return "[NOTE] output withheld: oversized line"
		}
		p.partial += segment
		if index < 0 {
			break
		}
		safe, next, _ := redactLine(p.partial, p.pendingEnd, p.extra)
		p.pendingEnd = next
		if strings.TrimSpace(safe) != "" {
			p.last = safe
		}
		p.partial = ""
		chunk = chunk[index+1:]
	}
	if p.partial == "" {
		return p.last
	}
	// Custom regexes can match arbitrary prefixes; never preview an unfinished
	// line against these. Known patterns retain ordinary no-newline progress,
	// but withhold any potential secret prefix until the line is complete.
	if p.pendingEnd != "" || len(p.extra) > 0 || strings.ContainsRune(p.partial, '\x1b') || possibleSecretPrefix(p.partial) {
		return "[REDACTED: incomplete output]"
	}
	return p.partial
}

func possibleSecretPrefix(text string) bool {
	for _, pattern := range secretPatterns {
		for n := 1; n <= len(pattern.prefix); n++ {
			if strings.HasSuffix(text, pattern.prefix[:n]) {
				return true
			}
		}
		if strings.Contains(text, pattern.prefix) {
			return true
		}
	}
	return false
}
