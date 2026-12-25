package output

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestIsTerminalWriterNonTTY(t *testing.T) {
	if IsTerminalWriter(&strings.Builder{}) {
		t.Fatal("strings.Builder must not be detected as TTY")
	}
	if IsTerminalWriter(&bytes.Buffer{}) {
		t.Fatal("bytes.Buffer must not be detected as TTY")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminalWriter(w) {
		t.Fatal("os.Pipe writer must not be detected as TTY")
	}
}

func TestHeartbeatReporterNonTTYGoUltraSparseAndFailureInterrupt(t *testing.T) {
	var buf strings.Builder
	reporter := HeartbeatReporter{Interactive: false}
	argv := []string{"go", "test", "-json", "./..."}
	emittedAt := []int{}

	for sec := 10; sec <= 360; sec += 10 {
		elapsed := time.Duration(sec) * time.Second
		last := fmt.Sprintf("=== RUN TestCase%d", sec)
		if sec%30 == 0 {
			last = fmt.Sprintf("running: internal/run (%d done, 1 active)", sec/30)
		}
		if reporter.EmitEvent(&buf, HeartbeatEvent{
			Argv: argv, Elapsed: elapsed, Idle: 400 * time.Millisecond, LastOutput: last, HasOutput: true, Signal: HeartbeatSignalRoutine,
		}) {
			emittedAt = append(emittedAt, sec)
		}
	}
	want := []int{60, 180, 300}
	if fmt.Sprint(emittedAt) != fmt.Sprint(want) {
		t.Fatalf("non-TTY Go ticks = %v, want %v:\n%s", emittedAt, want, buf.String())
	}

	// Failure interrupts immediately; duplicate within 10s throttle is suppressed.
	buf.Reset()
	r2 := HeartbeatReporter{Interactive: false}
	if !r2.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 20 * time.Second, Idle: 200 * time.Millisecond,
		LastOutput: "--- FAIL: TestBoom (0.01s)", HasOutput: true, Signal: HeartbeatSignalFailure,
	}) {
		t.Fatal("first failure must interrupt immediately on non-TTY")
	}
	if !strings.Contains(buf.String(), "failure detected:") || !strings.Contains(buf.String(), "TestBoom") {
		t.Fatalf("unexpected failure interrupt line: %q", buf.String())
	}
	if r2.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 25 * time.Second, Idle: 200 * time.Millisecond,
		LastOutput: "--- FAIL: TestBoom (0.01s)", HasOutput: true, Signal: HeartbeatSignalFailure,
	}) {
		t.Fatal("duplicate failure within 10s throttle must be suppressed")
	}
	// Another distinct failure after 10s interrupts again.
	if !r2.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 31 * time.Second, Idle: 100 * time.Millisecond,
		LastOutput: "--- FAIL: TestOther (0.02s)", HasOutput: true, Signal: HeartbeatSignalFailure,
	}) {
		t.Fatal("distinct failure after throttle window must interrupt")
	}

	// Failure followed by 60s stall with identical output MUST still interrupt with stalled duration.
	buf.Reset()
	if r2.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 80 * time.Second, Idle: 59 * time.Second,
		LastOutput: "--- FAIL: TestOther (0.02s)", HasOutput: true, Signal: HeartbeatSignalFailure,
	}) {
		t.Fatalf("59s idle after failure must not stall yet: %q", buf.String())
	}
	if !r2.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 91 * time.Second, Idle: 60 * time.Second,
		LastOutput: "--- FAIL: TestOther (0.02s)", HasOutput: true, Signal: HeartbeatSignalFailure,
	}) {
		t.Fatal("60s stall after unchanged failure must interrupt immediately")
	}
	if !strings.Contains(buf.String(), "stalled 60.0s after failure") {
		t.Fatalf("missing stalled-after-failure wording: %q", buf.String())
	}
}

func TestHeartbeatReporterNonTTYStallAndPostExit(t *testing.T) {
	var buf strings.Builder
	reporter := HeartbeatReporter{Interactive: false}
	argv := []string{"go", "test", "-json", "./internal/run"}

	// 59s idle does NOT trigger stalled (unified 60s threshold).
	if reporter.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 59 * time.Second, Idle: 59 * time.Second,
		LastOutput: "ok example.com/p 1.0s", HasOutput: true,
	}) {
		t.Fatalf("59s must not emit keepalive or stall on non-TTY: %q", buf.String())
	}
	// 60s idle triggers stalled immediately.
	if !reporter.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 60 * time.Second, Idle: 60 * time.Second,
		LastOutput: "TestSlow", HasOutput: true,
	}) {
		t.Fatal("60s idle must emit stalled immediately")
	}
	if !strings.Contains(buf.String(), `stalled 60.0s on "TestSlow"`) {
		t.Fatalf("missing stalled wording: %q", buf.String())
	}
	// MainExited interrupts immediately with post-exit message (never stalled on ok).
	buf.Reset()
	if !reporter.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 70 * time.Second, Idle: 70 * time.Second,
		LastOutput: "ok example.com/p 1.0s", HasOutput: true, MainExited: true,
	}) {
		t.Fatal("MainExited transition must interrupt immediately")
	}
	if !strings.Contains(buf.String(), "main process exited; waiting for output streams") || strings.Contains(buf.String(), "stalled") {
		t.Fatalf("unexpected MainExited wording: %q", buf.String())
	}
	// Repeated MainExited within 10s is suppressed.
	if reporter.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 75 * time.Second, Idle: 75 * time.Second,
		LastOutput: "ok example.com/p 1.0s", HasOutput: true, MainExited: true,
	}) {
		t.Fatal("repeated MainExited must not spam")
	}
	// Go AllPackagesFinished (PostExit without MainExited) interrupts once.
	buf.Reset()
	r2 := HeartbeatReporter{Interactive: false}
	msg := "all test packages finished (22 done); waiting for process exit"
	if !r2.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 40 * time.Second, Idle: 30 * time.Second,
		LastOutput: msg, HasOutput: true, Signal: HeartbeatSignalPostExit,
	}) {
		t.Fatal("PostExit signal must interrupt immediately")
	}
	if !strings.Contains(buf.String(), msg) {
		t.Fatalf("missing PostExit detail: %q", buf.String())
	}
	if r2.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 50 * time.Second, Idle: 40 * time.Second,
		LastOutput: msg, HasOutput: true, Signal: HeartbeatSignalPostExit,
	}) {
		t.Fatal("repeated PostExit signal must be suppressed")
	}

	// Stall -> recovery on suppressed non-TTY tick -> second distinct stall interrupts again.
	buf.Reset()
	r3 := HeartbeatReporter{Interactive: false}
	if !r3.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 70 * time.Second, Idle: 60 * time.Second,
		LastOutput: "TestOne", HasOutput: true, Signal: HeartbeatSignalRoutine,
	}) {
		t.Fatal("first stall must interrupt")
	}
	if r3.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 80 * time.Second, Idle: 1 * time.Second,
		LastOutput: "TestTwo", HasOutput: true, Signal: HeartbeatSignalRoutine,
	}) {
		t.Fatal("recovery tick within keepalive window must stay suppressed")
	}
	if !r3.EmitEvent(&buf, HeartbeatEvent{
		Argv: argv, Elapsed: 140 * time.Second, Idle: 60 * time.Second,
		LastOutput: "TestTwo", HasOutput: true, Signal: HeartbeatSignalRoutine,
	}) {
		t.Fatal("second distinct stall after recovery must interrupt immediately")
	}
}

func TestHeartbeatReporterNonTTYKeepaliveJitterTolerance(t *testing.T) {
	var buf strings.Builder
	r := HeartbeatReporter{Interactive: false}
	argv := []string{"go", "test", "-json", "./..."}
	if r.EmitEvent(&buf, HeartbeatEvent{Argv: argv, Elapsed: 59 * time.Second, Idle: 100 * time.Millisecond, LastOutput: "running: internal/run", HasOutput: true, Signal: HeartbeatSignalRoutine}) {
		t.Fatal("59.0s must remain suppressed")
	}
	for _, sec := range []time.Duration{59950 * time.Millisecond, 179950 * time.Millisecond, 299950 * time.Millisecond} {
		if !r.EmitEvent(&buf, HeartbeatEvent{Argv: argv, Elapsed: sec, Idle: 100 * time.Millisecond, LastOutput: "running: internal/run", HasOutput: true, Signal: HeartbeatSignalRoutine}) {
			t.Fatalf("keepalive at %v must not drift due to sub-second timer jitter", sec)
		}
	}
}

func TestHeartbeatReporterNonTTYPytestAndNodeMatrix(t *testing.T) {
	cases := []struct {
		name    string
		argv    []string
		routine func(sec int) string
		failure string
	}{
		{
			name:    "pytest",
			argv:    []string{"pytest", "-q"},
			routine: func(sec int) string { return fmt.Sprintf("%s [%3d%%]", strings.Repeat(".", sec/5), sec*100/360) },
			failure: "FAILED tests/test_a.py::test_x - AssertionError",
		},
		{
			name:    "node",
			argv:    []string{"npx", "vitest", "run"},
			routine: func(sec int) string { return fmt.Sprintf("✓ src/mod%d.test.ts (3 tests)", sec) },
			failure: "FAIL src/mod1.test.ts > breaks",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf strings.Builder
			r := HeartbeatReporter{Interactive: false}
			var ticks []int
			for sec := 10; sec <= 360; sec += 10 {
				if r.EmitEvent(&buf, HeartbeatEvent{
					Argv: tc.argv, Elapsed: time.Duration(sec) * time.Second,
					Idle: 300 * time.Millisecond, LastOutput: tc.routine(sec), HasOutput: true,
				}) {
					ticks = append(ticks, sec)
				}
			}
			want := []int{60, 180, 300}
			if fmt.Sprint(ticks) != fmt.Sprint(want) {
				t.Fatalf("%s non-TTY ticks = %v, want %v", tc.name, ticks, want)
			}
			// Text fallback failure interrupts immediately.
			buf.Reset()
			if !r.EmitEvent(&buf, HeartbeatEvent{
				Argv: tc.argv, Elapsed: 310 * time.Second,
				Idle: 100 * time.Millisecond, LastOutput: tc.failure, HasOutput: true,
			}) {
				t.Fatalf("%s failure text must interrupt immediately", tc.name)
			}
			if !strings.Contains(buf.String(), "failure detected:") {
				t.Fatalf("%s missing failure detected wording: %q", tc.name, buf.String())
			}
		})
	}
}

func TestHeartbeatReporterInteractiveTTYBackoffAndInterrupts(t *testing.T) {
	t.Run("Go routine does not reset TTY backoff", func(t *testing.T) {
		var buf strings.Builder
		r := HeartbeatReporter{Interactive: true}
		var ticks []int
		for sec := 10; sec <= 160; sec += 10 {
			if r.EmitEvent(&buf, HeartbeatEvent{
				Argv: []string{"go", "test", "./..."}, Elapsed: time.Duration(sec) * time.Second,
				Idle: 300 * time.Millisecond, LastOutput: fmt.Sprintf("=== RUN Test%d", sec), HasOutput: true,
			}) {
				ticks = append(ticks, sec)
			}
		}
		want := []int{10, 30, 60, 120}
		if fmt.Sprint(ticks) != fmt.Sprint(want) {
			t.Fatalf("TTY Go ticks = %v, want %v:\n%s", ticks, want, buf.String())
		}
	})

	t.Run("pytest dot-matrix ANSI stripped on TTY", func(t *testing.T) {
		var buf strings.Builder
		r := HeartbeatReporter{Interactive: true}
		raw := "\x1b[32m......\x1b[0m [ 25%]"
		if !r.Emit(&buf, []string{"pytest", "-q"}, 10*time.Second, 300*time.Millisecond, raw, true) {
			t.Fatal("first TTY tick must emit")
		}
		if strings.Contains(buf.String(), "\x1b[") || !strings.Contains(buf.String(), "active progress output") {
			t.Fatalf("ANSI not stripped or misclassified: %q", buf.String())
		}
		if !r.Emit(&buf, []string{"pytest", "-q"}, 20*time.Second, 61*time.Second, raw, true) {
			t.Fatal("stall transition (>=60s) must emit immediately")
		}
		if !strings.Contains(buf.String(), "stalled 61.0s after progress output") {
			t.Fatalf("missing stalled progress wording: %q", buf.String())
		}
	})

	t.Run("empty output backoff on TTY", func(t *testing.T) {
		var buf strings.Builder
		r := HeartbeatReporter{Interactive: true}
		var ticks []int
		for sec := 10; sec <= 160; sec += 10 {
			if r.Emit(&buf, []string{"pytest", "-q"}, time.Duration(sec)*time.Second, 0, "", false) {
				ticks = append(ticks, sec)
			}
		}
		want := []int{10, 30, 60, 120}
		if fmt.Sprint(ticks) != fmt.Sprint(want) {
			t.Fatalf("TTY empty ticks = %v, want %v", ticks, want)
		}
		if !strings.Contains(buf.String(), "no output yet") {
			t.Fatalf("missing no output yet: %s", buf.String())
		}
	})

	t.Run("withheld note interrupts immediately", func(t *testing.T) {
		var buf strings.Builder
		r := HeartbeatReporter{Interactive: false}
		if !r.EmitEvent(&buf, HeartbeatEvent{
			Argv: []string{"go", "test", "./..."}, Elapsed: 15 * time.Second,
			Idle: 100 * time.Millisecond, LastOutput: "[NOTE] output withheld: invalid [leak] extra_patterns",
			HasOutput: true, Signal: HeartbeatSignalWithheld,
		}) {
			t.Fatal("withheld note must interrupt immediately")
		}
		if !strings.Contains(buf.String(), "withheld") {
			t.Fatalf("missing withheld message: %q", buf.String())
		}
	})

	t.Run("failure interrupts and throttles on TTY", func(t *testing.T) {
		var buf strings.Builder
		r := HeartbeatReporter{Interactive: true}
		if !r.EmitEvent(&buf, HeartbeatEvent{
			Argv: []string{"go", "test", "./..."}, Elapsed: 5 * time.Second,
			Idle: 100 * time.Millisecond, LastOutput: "FAIL example.com/pkg TestBoom",
			HasOutput: true, Signal: HeartbeatSignalFailure,
		}) {
			t.Fatal("first TTY failure must interrupt immediately")
		}
		if r.EmitEvent(&buf, HeartbeatEvent{
			Argv: []string{"go", "test", "./..."}, Elapsed: 8 * time.Second,
			Idle: 100 * time.Millisecond, LastOutput: "FAIL example.com/pkg TestBoom",
			HasOutput: true, Signal: HeartbeatSignalFailure,
		}) {
			t.Fatal("duplicate TTY failure within throttle window must be suppressed")
		}
	})
}
