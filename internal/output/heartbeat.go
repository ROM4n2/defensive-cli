package output

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

type heartbeatKind int

const (
	heartbeatEmpty heartbeatKind = iota
	heartbeatProgressNoise
	heartbeatDiagnostic
)

const stalledThreshold = 20 * time.Second

var (
	ansiCSIRE     = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	dotProgressRE = regexp.MustCompile(`^[.sFxXE ]+(?:\[[ 0-9]{1,3}%\])?$`)
)

func stripANSI(text string) string {
	return ansiCSIRE.ReplaceAllString(text, "")
}

func classifyHeartbeat(cleaned string, hasOutput bool) heartbeatKind {
	if !hasOutput || cleaned == "" {
		return heartbeatEmpty
	}
	if dotProgressRE.MatchString(cleaned) {
		return heartbeatProgressNoise
	}
	return heartbeatDiagnostic
}

func backoffInterval(repeatCount int) time.Duration {
	switch repeatCount {
	case 0:
		return 20 * time.Second // 10s -> 30s
	case 1:
		return 30 * time.Second // 30s -> 60s
	default:
		return 60 * time.Second // 60s -> 120s -> 180s ...
	}
}

// HeartbeatReporter filters repetitive progress heartbeats using
// state-change-first emission and stepped backoff (10s -> 30s -> 60s).
type HeartbeatReporter struct {
	emitted         bool
	lastKind        heartbeatKind
	lastStalled     bool
	lastExcerpt     string
	lastEmitElapsed time.Duration
	repeatCount     int
}

// Emit writes a concise progress line to w when the run state changes or the
// stepped keepalive interval elapses. Returns true when a line was written.
func (r *HeartbeatReporter) Emit(w io.Writer, argv []string, elapsed, idle time.Duration, lastOutput string, hasOutput bool) bool {
	fullCleaned := strings.Join(strings.Fields(stripANSI(lastOutput)), " ")
	kind := classifyHeartbeat(fullCleaned, hasOutput)
	excerpt := collapseProgress(fullCleaned, 80)
	stalled := hasOutput && idle >= stalledThreshold

	stateChanged := !r.emitted ||
		kind != r.lastKind ||
		stalled != r.lastStalled ||
		(kind == heartbeatDiagnostic && excerpt != r.lastExcerpt)

	if stateChanged {
		r.repeatCount = 0
	} else {
		if elapsed-r.lastEmitElapsed < backoffInterval(r.repeatCount) {
			return false
		}
		r.repeatCount++
	}

	r.emitted = true
	r.lastKind = kind
	r.lastStalled = stalled
	r.lastExcerpt = excerpt
	r.lastEmitElapsed = elapsed

	label := collapseProgress(strings.Join(argv, " "), 80)
	var details string
	switch kind {
	case heartbeatEmpty:
		details = fmt.Sprintf("elapsed %.1fs, no output yet", elapsed.Seconds())
	case heartbeatProgressNoise:
		if stalled {
			details = fmt.Sprintf("elapsed %.1fs, stalled %.1fs after progress output", elapsed.Seconds(), idle.Seconds())
		} else {
			details = fmt.Sprintf("elapsed %.1fs, active progress output", elapsed.Seconds())
		}
	case heartbeatDiagnostic:
		if stalled {
			details = fmt.Sprintf("elapsed %.1fs, stalled %.1fs on \"%s\"", elapsed.Seconds(), idle.Seconds(), excerpt)
		} else {
			details = fmt.Sprintf("elapsed %.1fs, last output %.1fs ago: \"%s\"", elapsed.Seconds(), idle.Seconds(), excerpt)
		}
	}
	fmt.Fprintf(w, "[RUN] %s still running (%s)\n", label, details)
	return true
}
