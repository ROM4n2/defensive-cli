package output

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestHeartbeatReporterDotMatrixBackoff(t *testing.T) {
	var oldBuf, newBuf strings.Builder
	var reporter HeartbeatReporter
	argv := []string{"pytest", "-q"}
	emittedAt := []int{}

	for sec := 10; sec <= 160; sec += 10 {
		elapsed := time.Duration(sec) * time.Second
		pct := sec * 100 / 168
		last := fmt.Sprintf("%s [%3d%%]", strings.Repeat(".", sec/2), pct)
		ProgressHeartbeat(&oldBuf, argv, elapsed, 500*time.Millisecond, last, true)
		if reporter.Emit(&newBuf, argv, elapsed, 500*time.Millisecond, last, true) {
			emittedAt = append(emittedAt, sec)
		}
	}

	got := newBuf.String()
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("emitted %d lines at %v, want 4 (10,30,60,120):\n%s", len(lines), emittedAt, got)
	}
	wantTicks := []int{10, 30, 60, 120}
	for i, want := range wantTicks {
		if emittedAt[i] != want {
			t.Fatalf("emittedAt = %v, want %v", emittedAt, wantTicks)
		}
	}
	if strings.Contains(got, ".....") || !strings.Contains(got, "active progress output") {
		t.Fatalf("dot noise leaked or missing active label:\n%s", got)
	}
	oldLines := len(strings.Split(strings.TrimSuffix(oldBuf.String(), "\n"), "\n"))
	t.Logf("168s dot-matrix: lines %d -> %d, bytes %d -> %d", oldLines, len(lines), oldBuf.Len(), newBuf.Len())
}

func TestHeartbeatReporterDiagnosticChangeAndStallTransition(t *testing.T) {
	var buf strings.Builder
	var reporter HeartbeatReporter
	argv := []string{"go", "test", "./..."}

	// First diagnostic line emits immediately.
	if !reporter.Emit(&buf, argv, 10*time.Second, 500*time.Millisecond, "TestAlpha", true) {
		t.Fatal("first tick must emit")
	}
	// Same line at 20s is suppressed.
	if reporter.Emit(&buf, argv, 20*time.Second, 10*time.Second, "TestAlpha", true) {
		t.Fatal("unchanged diagnostic at 20s must be suppressed")
	}
	// Transition to stalled (>=20s idle) emits immediately even on same line.
	if !reporter.Emit(&buf, argv, 30*time.Second, 20500*time.Millisecond, "TestAlpha", true) {
		t.Fatal("stall transition must emit immediately")
	}
	if !strings.Contains(buf.String(), `stalled 20.5s on "TestAlpha"`) {
		t.Fatalf("missing stall wording:\n%s", buf.String())
	}
	// Continuing stalled on same line at 40s is suppressed.
	if reporter.Emit(&buf, argv, 40*time.Second, 30500*time.Millisecond, "TestAlpha", true) {
		t.Fatal("unchanged stalled tick at 40s must be suppressed")
	}
	// New diagnostic line emits immediately and resets stalled/backoff.
	if !reporter.Emit(&buf, argv, 50*time.Second, 200*time.Millisecond, "TestBeta", true) {
		t.Fatal("new diagnostic line must emit immediately")
	}
	if !strings.Contains(buf.String(), `last output 0.2s ago: "TestBeta"`) {
		t.Fatalf("missing TestBeta active wording:\n%s", buf.String())
	}
}

func TestHeartbeatReporterEmptyProgressStallPartialAndANSI(t *testing.T) {
	t.Run("no output yet backoff", func(t *testing.T) {
		var buf strings.Builder
		var reporter HeartbeatReporter
		var ticks []int
		for sec := 10; sec <= 160; sec += 10 {
			if reporter.Emit(&buf, []string{"pytest", "-q"}, time.Duration(sec)*time.Second, 0, "", false) {
				ticks = append(ticks, sec)
			}
		}
		want := []int{10, 30, 60, 120}
		if len(ticks) != len(want) {
			t.Fatalf("empty ticks = %v, want %v", ticks, want)
		}
		for i := range want {
			if ticks[i] != want[i] {
				t.Fatalf("empty ticks = %v, want %v", ticks, want)
			}
		}
		if !strings.Contains(buf.String(), "no output yet") {
			t.Fatalf("missing no output yet: %s", buf.String())
		}
	})

	t.Run("partial no-newline line preserved", func(t *testing.T) {
		var buf strings.Builder
		var reporter HeartbeatReporter
		if !reporter.Emit(&buf, []string{"pytest", "-q"}, 10*time.Second, 100*time.Millisecond, "partial-progress...", true) {
			t.Fatal("partial diagnostic must emit")
		}
		if !strings.Contains(buf.String(), `"partial-progress..."`) {
			t.Fatalf("partial output lost: %s", buf.String())
		}
	})

	t.Run("ANSI stripped before classification", func(t *testing.T) {
		var buf strings.Builder
		var reporter HeartbeatReporter
		raw := "\x1b[32m......\x1b[0m [ 25%]"
		if !reporter.Emit(&buf, []string{"pytest", "-q"}, 10*time.Second, 300*time.Millisecond, raw, true) {
			t.Fatal("first tick must emit")
		}
		if strings.Contains(buf.String(), "\x1b[") || !strings.Contains(buf.String(), "active progress output") {
			t.Fatalf("ANSI not stripped or misclassified: %q", buf.String())
		}
		if !reporter.Emit(&buf, []string{"pytest", "-q"}, 20*time.Second, 21*time.Second, raw, true) {
			t.Fatal("progress stall transition must emit")
		}
		if !strings.Contains(buf.String(), "stalled 21.0s after progress output") {
			t.Fatalf("missing stalled progress wording: %q", buf.String())
		}
	})
}
