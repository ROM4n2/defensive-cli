package output

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

// HeartbeatSignal describes the semantic class of a live progress tick.
type HeartbeatSignal int

const (
	HeartbeatSignalAuto HeartbeatSignal = iota
	HeartbeatSignalRoutine
	HeartbeatSignalFailure
	HeartbeatSignalPostExit
	HeartbeatSignalWithheld
)

// HeartbeatEvent carries structured progress context for filtering and rendering.
type HeartbeatEvent struct {
	Argv       []string
	Elapsed    time.Duration
	Idle       time.Duration
	LastOutput string
	HasOutput  bool
	Signal     HeartbeatSignal
	MainExited bool
}

type heartbeatKind int

const (
	heartbeatEmpty heartbeatKind = iota
	heartbeatDotProgress
	heartbeatRoutine
	heartbeatFailure
	heartbeatPostExit
	heartbeatWithheld
)

const (
	// stalledThreshold aligns terminal stall wording with run.HeartbeatStalledThreshold.
	stalledThreshold         = 60 * time.Second
	nonTTYFirstInterval      = 60 * time.Second
	nonTTYRepeatInterval     = 120 * time.Second
	highSignalThrottle       = 10 * time.Second
	keepaliveJitterTolerance = 500 * time.Millisecond
)

var (
	ansiCSIRE     = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	dotProgressRE = regexp.MustCompile(`^[.sFxXE ]+(?:\[[ 0-9]{1,3}%\])?$`)
)

// IsTerminalWriter reports whether w is backed by an interactive character device.
func IsTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func stripANSI(text string) string {
	return ansiCSIRE.ReplaceAllString(text, "")
}

func isFailureText(cleaned string) bool {
	for _, prefix := range []string{"--- FAIL:", "FAIL\t", "FAIL ", "FAILED ", "panic:", "ERROR ", "× ", "✕ "} {
		if strings.HasPrefix(cleaned, prefix) {
			return true
		}
	}
	return strings.Contains(cleaned, "AssertionError") || strings.Contains(cleaned, "panic:")
}

func classifyHeartbeat(cleaned string, hasOutput bool, signal HeartbeatSignal, mainExited bool) heartbeatKind {
	if mainExited {
		return heartbeatPostExit
	}
	switch signal {
	case HeartbeatSignalWithheld:
		return heartbeatWithheld
	case HeartbeatSignalPostExit:
		return heartbeatPostExit
	case HeartbeatSignalFailure:
		return heartbeatFailure
	case HeartbeatSignalRoutine:
		if !hasOutput || cleaned == "" {
			return heartbeatEmpty
		}
		if dotProgressRE.MatchString(cleaned) {
			return heartbeatDotProgress
		}
		return heartbeatRoutine
	}
	if !hasOutput || cleaned == "" {
		return heartbeatEmpty
	}
	if strings.HasPrefix(cleaned, "[NOTE] ") && strings.Contains(cleaned, "withheld") {
		return heartbeatWithheld
	}
	if isFailureText(cleaned) {
		return heartbeatFailure
	}
	if dotProgressRE.MatchString(cleaned) {
		return heartbeatDotProgress
	}
	return heartbeatRoutine
}

func ttyBackoffInterval(repeatCount int) time.Duration {
	switch repeatCount {
	case 0:
		return 20 * time.Second // 10s -> 30s
	case 1:
		return 30 * time.Second // 30s -> 60s
	default:
		return 60 * time.Second // 60s -> 120s -> 180s ...
	}
}

// HeartbeatReporter filters live progress heartbeats with TTY/non-TTY splitting.
// Zero value defaults to non-TTY (ultra-sparse 60s -> 120s keepalive with immediate
// anomaly interrupts) so piped agent harnesses never receive routine noise spam.
type HeartbeatReporter struct {
	Interactive           bool
	emitted               bool
	lastKeepaliveDone     bool
	lastKeepaliveElapsed  time.Duration
	lastHighSignalElapsed time.Duration
	lastStalled           bool
	lastFailureExcerpt    string
	lastPostExit          bool
	lastMainExited        bool
	lastWithheld          bool
	ttyRepeatCount        int
}

// Emit adapts legacy unstructured callers to EmitEvent using auto classification.
func (r *HeartbeatReporter) Emit(w io.Writer, argv []string, elapsed, idle time.Duration, lastOutput string, hasOutput bool) bool {
	return r.EmitEvent(w, HeartbeatEvent{
		Argv:       argv,
		Elapsed:    elapsed,
		Idle:       idle,
		LastOutput: lastOutput,
		HasOutput:  hasOutput,
		Signal:     HeartbeatSignalAuto,
	})
}

// EmitEvent writes a concise progress line to w when warranted by the current
// mode (TTY vs non-TTY) and signal severity. Returns true when a line was written.
func (r *HeartbeatReporter) EmitEvent(w io.Writer, ev HeartbeatEvent) bool {
	fullCleaned := strings.Join(strings.Fields(stripANSI(ev.LastOutput)), " ")
	kind := classifyHeartbeat(fullCleaned, ev.HasOutput, ev.Signal, ev.MainExited)
	excerpt := collapseProgress(fullCleaned, 80)
	isPostExit := kind == heartbeatPostExit
	stalled := !isPostExit && ev.HasOutput && ev.Idle >= stalledThreshold

	highSignal := false
	switch {
	case ev.MainExited && !r.lastMainExited:
		highSignal = true
	case isPostExit && !r.lastPostExit:
		highSignal = true
	case kind == heartbeatWithheld && !r.lastWithheld:
		highSignal = true
	case kind == heartbeatFailure:
		if r.lastFailureExcerpt == "" || (excerpt != r.lastFailureExcerpt && ev.Elapsed-r.lastHighSignalElapsed >= highSignalThrottle) {
			highSignal = true
		}
	}
	if stalled && !r.lastStalled {
		highSignal = true
	}

	if !stalled {
		r.lastStalled = false
	}
	if !isPostExit {
		r.lastPostExit = false
	}
	if !highSignal {
		if isPostExit {
			return false
		}
		if r.Interactive {
			if r.emitted && ev.Elapsed-r.lastKeepaliveElapsed+keepaliveJitterTolerance < ttyBackoffInterval(r.ttyRepeatCount) {
				return false
			}
			if r.emitted {
				r.ttyRepeatCount++
			}
		} else {
			if !r.lastKeepaliveDone {
				if ev.Elapsed+keepaliveJitterTolerance < nonTTYFirstInterval {
					return false
				}
			} else if ev.Elapsed-r.lastKeepaliveElapsed+keepaliveJitterTolerance < nonTTYRepeatInterval {
				return false
			}
		}
	}

	r.emitted = true
	r.lastKeepaliveDone = true
	r.lastKeepaliveElapsed = ev.Elapsed
	r.lastStalled = stalled
	if isPostExit {
		r.lastPostExit = true
	}
	if ev.MainExited {
		r.lastMainExited = true
	}
	if kind == heartbeatWithheld {
		r.lastWithheld = true
	}
	if highSignal {
		r.lastHighSignalElapsed = ev.Elapsed
		if kind == heartbeatFailure {
			r.lastFailureExcerpt = excerpt
		}
	}

	label := collapseProgress(strings.Join(ev.Argv, " "), 80)
	details := formatHeartbeatDetails(kind, ev.Elapsed, ev.Idle, excerpt, stalled, ev.MainExited)
	fmt.Fprintf(w, "[RUN] %s still running (%s)\n", label, details)
	return true
}

func formatHeartbeatDetails(kind heartbeatKind, elapsed, idle time.Duration, excerpt string, stalled, mainExited bool) string {
	switch {
	case mainExited:
		return fmt.Sprintf("elapsed %.1fs, main process exited; waiting for output streams", elapsed.Seconds())
	case kind == heartbeatPostExit:
		if excerpt != "" {
			return fmt.Sprintf("elapsed %.1fs, %s", elapsed.Seconds(), excerpt)
		}
		return fmt.Sprintf("elapsed %.1fs, waiting for process exit", elapsed.Seconds())
	case kind == heartbeatWithheld:
		return fmt.Sprintf("elapsed %.1fs, %s", elapsed.Seconds(), excerpt)
	case kind == heartbeatFailure:
		if stalled {
			return fmt.Sprintf("elapsed %.1fs, stalled %.1fs after failure \"%s\"", elapsed.Seconds(), idle.Seconds(), excerpt)
		}
		return fmt.Sprintf("elapsed %.1fs, failure detected: \"%s\"", elapsed.Seconds(), excerpt)
	case kind == heartbeatEmpty:
		return fmt.Sprintf("elapsed %.1fs, no output yet", elapsed.Seconds())
	case kind == heartbeatDotProgress:
		if stalled {
			return fmt.Sprintf("elapsed %.1fs, stalled %.1fs after progress output", elapsed.Seconds(), idle.Seconds())
		}
		return fmt.Sprintf("elapsed %.1fs, active progress output", elapsed.Seconds())
	default:
		if stalled {
			return fmt.Sprintf("elapsed %.1fs, stalled %.1fs on \"%s\"", elapsed.Seconds(), idle.Seconds(), excerpt)
		}
		return fmt.Sprintf("elapsed %.1fs, last output %.1fs ago: \"%s\"", elapsed.Seconds(), idle.Seconds(), excerpt)
	}
}
