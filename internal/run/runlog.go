package run

import (
	"regexp"
	"strings"

	"github.com/ROM4n2/defensive-cli/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/internal/config"
	"github.com/ROM4n2/defensive-cli/internal/engine"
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

type outputPolicy struct {
	extra   []*regexp.Regexp
	invalid bool
}

func newOutputPolicy(cfg config.Config) outputPolicy {
	extra, err := leak.CompileExtraPatterns(cfg.LeakExtraPatterns)
	return outputPolicy{extra: extra, invalid: err != nil}
}

func (p outputPolicy) preview(argv []string) func(int, string) string {
	if p.invalid {
		return func(int, string) string { return "[NOTE] output withheld: invalid [leak] extra_patterns" }
	}
	streams := [2]*leak.Preview{leak.NewPreview(p.extra), leak.NewPreview(p.extra)}
	if !engine.IsGoTest(argv) {
		return func(stream int, chunk string) string { return streams[stream].Write(chunk) }
	}
	native := &goPreview{}
	return func(stream int, chunk string) string {
		if stream == 0 {
			return native.write(chunk, streams[stream].Write)
		}
		return streams[stream].Write(chunk)
	}
}

// finishRunOutput redacts all final engine output before rendering or saving.
// The spill decision uses the original captured size; verdicts are unchanged.
func finishRunOutput(root string, policy outputPolicy, result *Result) {
	if result == nil || result.Tail == "" {
		return
	}
	spill := result.Kind == KindBlocked && exceedsInlineBudget(result.Tail)
	if policy.invalid {
		// Do not echo the invalid pattern (it may itself contain sensitive
		// text) or fall back to an incomplete redaction policy.
		result.Tail = "[NOTE] engine output withheld: invalid [leak] extra_patterns; fix .dfs.toml."
		if spill {
			result.LogSpill = &LogSpill{WriteError: "invalid [leak] extra_patterns"}
		}
		return
	}
	safe, redacted := leak.RedactSecrets(result.Tail, policy.extra)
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
