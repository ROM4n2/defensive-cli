package run

import (
	"regexp"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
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
	fn, _ := p.previewWithSignal(argv)
	return fn
}

func (p outputPolicy) previewWithSignal(argv []string) (func(int, string) string, func() (HeartbeatSignal, string)) {
	if p.invalid {
		const msg = "[NOTE] output withheld: invalid [leak] extra_patterns"
		return func(int, string) string { return msg }, func() (HeartbeatSignal, string) { return HeartbeatWithheld, msg }
	}
	streams := [2]*leak.Preview{leak.NewPreview(p.extra), leak.NewPreview(p.extra)}
	if !engine.IsGoTest(argv) {
		return func(stream int, chunk string) string { return streams[stream].Write(chunk) },
			func() (HeartbeatSignal, string) { return HeartbeatAuto, "" }
	}
	native := &goPreview{
		redactStatic: func(text string) string {
			safe, _ := leak.RedactSecrets(text, p.extra)
			return safe
		},
	}
	return func(stream int, chunk string) string {
			if stream == 0 {
				return native.write(chunk, streams[stream].Write)
			}
			return streams[stream].Write(chunk)
		},
		native.snapshot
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
