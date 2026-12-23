// Package gate owns progressive gate decisions (Stop evaluation, ordering, retry
// escalation). It receives facts from application/infrastructure and performs no I/O.
package gate

import (
	"fmt"
	"regexp"
	"strings"
)

const SkipPragma = "dfs-allow-skip"

var ignoredStatusPrefixes = []string{".dfs/", ".worktrees/"}

type Change struct {
	Code string
	Rel  string
}

type Line struct {
	Rel  string
	No   int
	Text string
}

type Input struct {
	Entries         []Change
	AddedLines      []Line
	ProtectedPaths  []string
	SkipMarkers     []string
	Files           int
	Lines           int
	HasTreeHash     bool
	TreeHash        string
	ReceiptTree     string
	EvidenceMatches bool
	FailCount       int
	MaxFiles        int
	MaxChangedLines int
	MaxStopFailures int
}

const (
	BasisClean   = "clean"
	BasisReceipt = "receipt"
)

type Verdict struct {
	Allow         bool
	SaveState     bool
	NeedsReset    bool
	NextFailCount int
	Basis         string
	Reason        string
	Action        string
	Retry         bool
}

func FilterPrivate(entries []Change) []Change {
	filtered := make([]Change, 0, len(entries))
	for _, entry := range entries {
		ignored := false
		for _, prefix := range ignoredStatusPrefixes {
			trimmed := strings.TrimSuffix(prefix, "/")
			if entry.Rel == trimmed || strings.HasPrefix(entry.Rel, prefix) {
				ignored = true
				break
			}
		}
		if !ignored {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

func Evaluate(input Input) Verdict {
	entries := FilterPrivate(input.Entries)
	if len(entries) == 0 {
		return Verdict{Allow: true, NeedsReset: input.FailCount != 0, Basis: BasisClean}
	}
	if hits := ProtectedHits(entries, input.ProtectedPaths); len(hits) > 0 {
		shown := hits
		if len(shown) > 3 {
			shown = shown[:3]
		}
		return block(input,
			"protected path modified: "+strings.Join(shown, ", "),
			"revert those paths; guard/config edits need the user's explicit approval")
	}
	if input.Files > input.MaxFiles || input.Lines > input.MaxChangedLines {
		return block(input,
			fmt.Sprintf("diff budget exceeded: %d file(s) / %d line(s) (limit %d / %d)",
				input.Files, input.Lines, input.MaxFiles, input.MaxChangedLines),
			"split the work into a smaller step, then re-run the tests")
	}
	if hits := NewSkipHits(input.AddedLines, input.SkipMarkers); len(hits) > 0 {
		reason := "newly added skip marker: " + hits[0]
		if len(hits) > 1 {
			reason += fmt.Sprintf(" (+%d more)", len(hits)-1)
		}
		return block(input, reason,
			"fix the test instead of skipping it; use '# dfs-allow-skip' only for a reviewed exception")
	}
	if !input.HasTreeHash || input.TreeHash == "" {
		return block(input,
			"cannot compute the worktree tree hash",
			"verify `git add -A` / `git write-tree` work in this repository")
	}
	if !input.EvidenceMatches {
		verified := shortHash(input.ReceiptTree)
		if verified == "" {
			verified = "none"
		}
		return block(input,
			fmt.Sprintf("worktree does not match the last verified tree (verified=%s, now=%s)",
				verified, shortHash(input.TreeHash)),
			"run bare `dfs-cli run` (with no target path) to record a receipt before ending the turn")
	}
	return Verdict{Allow: true, NeedsReset: input.FailCount != 0, Basis: BasisReceipt}
}

func block(input Input, reason, action string) Verdict {
	next := input.FailCount + 1
	verdict := Verdict{SaveState: true, NextFailCount: next}
	if next >= input.MaxStopFailures {
		verdict.Reason = fmt.Sprintf("%s — %d consecutive blocks", reason, next)
		verdict.Action = "do not modify files again; stop and report the blocker to the user now."
		verdict.Retry = false
		return verdict
	}
	verdict.Reason = reason
	verdict.Action = fmt.Sprintf("%s (attempt %d/%d).", action, next, input.MaxStopFailures)
	verdict.Retry = true
	return verdict
}

func shortHash(value string) string {
	if len(value) > 10 {
		return value[:10]
	}
	return value
}

func ProtectedHits(entries []Change, patterns []string) []string {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		compiled = append(compiled, regexp.MustCompile("^"+GlobToRegex(pattern)+"$"))
	}
	hits := make([]string, 0)
	for _, entry := range entries {
		for _, rx := range compiled {
			if rx.MatchString(entry.Rel) {
				hits = append(hits, entry.Rel)
				break
			}
		}
	}
	return hits
}

func GlobToRegex(pattern string) string {
	runes := []rune(pattern)
	var out strings.Builder
	for index := 0; index < len(runes); {
		char := runes[index]
		if char == '*' {
			if index+1 < len(runes) && runes[index+1] == '*' {
				index += 2
				if index < len(runes) && runes[index] == '/' {
					index++
					out.WriteString("(?:.*/)?")
				} else {
					out.WriteString(".*")
				}
				continue
			}
			out.WriteString("[^/]*")
			index++
			continue
		}
		if char == '?' {
			out.WriteString("[^/]")
			index++
			continue
		}
		out.WriteString(regexp.QuoteMeta(string(char)))
		index++
	}
	return out.String()
}

func NewSkipHits(lines []Line, markers []string) []string {
	hits := make([]string, 0)
	for _, line := range lines {
		if strings.Contains(line.Text, SkipPragma) {
			continue
		}
		for _, marker := range markers {
			if strings.Contains(line.Text, marker) {
				hits = append(hits, fmt.Sprintf("%s:%d: '%s'", line.Rel, line.No, marker))
				break
			}
		}
	}
	return hits
}

func isLineBreak(char rune) bool {
	switch char {
	case '\n', '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}

// LineCount mirrors Python str.splitlines() length for untracked budget accounting.
func LineCount(text string) int {
	if text == "" {
		return 0
	}
	runes := []rune(text)
	count := 0
	for index := 0; index < len(runes); {
		count++
		for index < len(runes) && !isLineBreak(runes[index]) {
			index++
		}
		if index >= len(runes) {
			break
		}
		if runes[index] == '\r' && index+1 < len(runes) && runes[index+1] == '\n' {
			index += 2
			continue
		}
		index++
	}
	return count
}
