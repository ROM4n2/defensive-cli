package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
)

const (
	// RunLogFileName stores the latest spilled failure/timeout output per worktree.
	RunLogFileName = "dfs-last-run.log"
	// MaxRunLogBytes caps persisted run logs at 1 MiB.
	MaxRunLogBytes = 1 << 20
)

func RunLogPath(gitDir string) string {
	return filepath.Join(gitDir, RunLogFileName)
}

// SaveRunLog atomically writes text to path, normalizing line endings to LF and
// applying UTF-8-safe head+tail truncation if text exceeds MaxRunLogBytes.
func SaveRunLog(path, text string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	if normalized != "" && !strings.HasSuffix(normalized, "\n") {
		normalized += "\n"
	}
	truncated := false
	out := normalized
	if len(out) > MaxRunLogBytes {
		out = truncateUTF8HeadTail(out, MaxRunLogBytes)
		truncated = true
	}
	return truncated, fsio.AtomicReplace(path, []byte(out))
}

func truncateUTF8HeadTail(text string, limit int) string {
	headBudget := limit / 4
	headEnd := headBudget
	for headEnd > 0 && !utf8.RuneStart(text[headEnd]) {
		headEnd--
	}
	// Reserve room for the omission notice before sizing the tail.
	placeholder := fmt.Sprintf("\n... (%d byte(s) omitted to stay within 1 MiB run log limit) ...\n", len(text))
	tailBudget := limit - headEnd - len(placeholder)
	if tailBudget < 0 {
		tailBudget = 0
	}
	tailStart := len(text) - tailBudget
	if tailStart < headEnd {
		tailStart = headEnd
	}
	for tailStart < len(text) && !utf8.RuneStart(text[tailStart]) {
		tailStart++
	}
	omitted := tailStart - headEnd
	marker := fmt.Sprintf("\n... (%d byte(s) omitted to stay within 1 MiB run log limit) ...\n", omitted)
	if headEnd+len(marker)+(len(text)-tailStart) > limit {
		excess := headEnd + len(marker) + (len(text) - tailStart) - limit
		tailStart += excess
		for tailStart < len(text) && !utf8.RuneStart(text[tailStart]) {
			tailStart++
		}
		omitted = tailStart - headEnd
		marker = fmt.Sprintf("\n... (%d byte(s) omitted to stay within 1 MiB run log limit) ...\n", omitted)
	}
	return text[:headEnd] + marker + text[tailStart:]
}
