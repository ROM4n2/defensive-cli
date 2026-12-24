package run

import (
	"strings"

	"github.com/ROM4n2/defensive-cli/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/internal/config"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/storage"
)

const (
	runLogSpillLines = 40
	runLogSpillBytes = 4096
)

// LogSpill records where oversized failure/timeout output was saved (or why it failed).
type LogSpill struct {
	Path       string
	Truncated  bool
	Redacted   int
	WriteError string
}

func exceedsInlineBudget(tail string) bool {
	if len(tail) > runLogSpillBytes {
		return true
	}
	trimmed := strings.TrimRight(strings.ReplaceAll(tail, "\r\n", "\n"), "\n")
	if trimmed == "" {
		return false
	}
	return strings.Count(trimmed, "\n")+1 > runLogSpillLines
}

// maybeSpillRunLog saves oversized blocked/timeout output to <git-dir>/dfs-last-run.log
// after secret redaction. Write failures never override the original run outcome.
func maybeSpillRunLog(root string, cfg config.Config, result *Result) {
	if result == nil || result.Kind != KindBlocked || result.Tail == "" {
		return
	}
	if !exceedsInlineBudget(result.Tail) {
		return
	}
	gitDir, ok := git.Dir(root)
	if !ok {
		return
	}
	extra, _ := leak.CompileExtraPatterns(cfg.LeakExtraPatterns)
	safe, redacted := leak.RedactSecrets(result.Tail, extra)
	path := storage.RunLogPath(gitDir)
	truncated, err := storage.SaveRunLog(path, safe)
	if err != nil {
		result.LogSpill = &LogSpill{WriteError: err.Error()}
		return
	}
	result.LogSpill = &LogSpill{
		Path:      path,
		Truncated: truncated,
		Redacted:  redacted,
	}
}
