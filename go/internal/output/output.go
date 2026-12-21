// Package output owns agent-facing rendering: the two-line block contract, bounded
// engine tail and receipt success lines.
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
)

const TailLines = 40

func Block(w io.Writer, reason, action string) {
	fmt.Fprintf(w, "[BLOCK] %s\n[NEXT] %s\n", reason, action)
}

func ShortHash(value string) string {
	if len(value) > 10 {
		return value[:10]
	}
	return value
}

func Tail(w io.Writer, text string) {
	trimmed := strings.TrimRightFunc(text, unicode.IsSpace)
	if trimmed == "" {
		return
	}
	normalized := strings.ReplaceAll(trimmed, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) > TailLines {
		fmt.Fprintf(w, "... (%d earlier line(s) omitted)\n", len(lines)-TailLines)
		lines = lines[len(lines)-TailLines:]
	}
	for _, line := range lines {
		fmt.Fprintln(w, line)
	}
}

func Verified(w io.Writer, scope, treeHash string) {
	fmt.Fprintf(w, "verified: %s @ tree %s\n", scope, ShortHash(treeHash))
}

func VerifiedRepository(w io.Writer, scope, treeHash string) {
	fmt.Fprintf(w, "verified (repository): %s @ tree %s\n", scope, ShortHash(treeHash))
}

func Targeted(w io.Writer, scope, treeHash string) {
	fmt.Fprintf(w, "targeted pass (no stop-gate receipt): %s @ tree %s\n", scope, ShortHash(treeHash))
	fmt.Fprintln(w, "[NEXT] run bare `dfs-cli run` (without a target path) before ending the turn to record the stop-gate receipt.")
}

func JSONLine(w io.Writer, payload any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(payload)
}
