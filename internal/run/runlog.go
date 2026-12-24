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

// maybeSpillRunLog redacts final failure output before rendering or saving it.
// The spill decision uses the original captured size; failure verdicts are unchanged.
func maybeSpillRunLog(root string, cfg config.Config, result *Result) {
	if result == nil || result.Kind != KindBlocked || result.Tail == "" {
		return
	}
	spill := exceedsInlineBudget(result.Tail)
	extra, err := leak.CompileExtraPatterns(cfg.LeakExtraPatterns)
	if err != nil {
		// Do not echo the invalid pattern (it may itself contain sensitive
		// text) or fall back to an incomplete redaction policy.
		result.Tail = "[NOTE] failure output withheld: invalid [leak] extra_patterns; fix .dfs.toml."
		if spill {
			result.LogSpill = &LogSpill{WriteError: "invalid [leak] extra_patterns"}
		}
		return
	}
	safe, redacted := leak.RedactSecrets(result.Tail, extra)
	result.Tail = safe
	if !spill {
		return
	}
	gitDir, ok := git.Dir(root)
	if !ok {
		return
	}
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
