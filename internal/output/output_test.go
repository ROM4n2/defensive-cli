package output

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestProgressHeartbeatFormattingAndBounds(t *testing.T) {
	var buffer strings.Builder
	ProgressHeartbeat(&buffer, []string{"go", "test", "./..."}, 12500*time.Millisecond, 300*time.Millisecond, "latest   output\nline two", true)
	got := buffer.String()
	want := "[RUN] go test ./... still running (elapsed 12.5s, last output 0.3s ago: \"latest output line two\")\n"
	if got != want {
		t.Fatalf("heartbeat = %q want %q", got, want)
	}

	buffer.Reset()
	ProgressHeartbeat(&buffer, []string{"pytest", "-q"}, 10*time.Second, 0, "", false)
	if got := buffer.String(); got != "[RUN] pytest -q still running (elapsed 10.0s, no output yet)\n" {
		t.Fatalf("empty heartbeat = %q", got)
	}

	buffer.Reset()
	longLabel := strings.Repeat("a", 100)
	longOutput := strings.Repeat("b", 100)
	ProgressHeartbeat(&buffer, []string{longLabel}, 10*time.Second, 0, longOutput, true)
	got = buffer.String()
	if !strings.Contains(got, "[RUN] "+strings.Repeat("a", 77)+"... still running") {
		t.Fatalf("label not bounded: %q", got)
	}
	if !strings.Contains(got, "\""+strings.Repeat("b", 77)+"...\")") {
		t.Fatalf("excerpt not bounded: %q", got)
	}
}

func TestFailureTailKeepsGoTimeoutHeaderWithinBudget(t *testing.T) {
	header := "panic: test timed out after 100ms\nrunning tests:\n\tTestHang (100ms)\n\n"
	stack := "goroutine 21 [select]:\nexample.com/demo.TestHang(0x1)\n\t/workspace/demo/timeout_test.go:7 +0x1\n\n"
	text := strings.Repeat("earlier-package\n", 45) + header + strings.Repeat("noise\n", 50) + "\n" + stack + strings.Repeat("stack\n", 80) + "FAIL\n"
	var buffer strings.Builder
	FailureTail(&buffer, strings.ReplaceAll(text, "\n", "\r\n"))
	got := buffer.String()
	for _, want := range []string{"panic: test timed out after 100ms", "running tests:", "TestHang (100ms)", "timeout_test.go:7", "... (45 earlier line(s) omitted)", "intermediate line(s) omitted", "FAIL\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	contentLines := 0
	for _, line := range lines {
		if !strings.HasPrefix(line, "... (") {
			contentLines++
		}
	}
	if contentLines > timeoutHeaderLines+timeoutStackLines+timeoutSummaryLines || strings.Count(got, "panic: test timed out") != 1 {
		t.Fatalf("diagnostic exceeds budget or duplicates panic: %q", got)
	}

	// The closest possible clipped header still fits without overlap.
	buffer.Reset()
	FailureTail(&buffer, header+strings.Repeat("stack\n", 38))
	if strings.Count(buffer.String(), "panic: test timed out") != 1 || !strings.Contains(buffer.String(), "TestHang") {
		t.Fatalf("near-boundary header missing or duplicated: %q", buffer.String())
	}
}

func TestFailureTailPreservesOrdinaryOutput(t *testing.T) {
	for _, text := range []string{
		"", "short error\n", strings.Repeat("noise\n", 100) + "FAIL",
		"panic: test timed out after 100ms\nrunning tests:\n\tTestHang (100ms)\nFAIL",
	} {
		var normal, failed strings.Builder
		Tail(&normal, text)
		FailureTail(&failed, text)
		if failed.String() != normal.String() {
			t.Fatalf("ordinary output changed: got %q want %q", failed.String(), normal.String())
		}
	}
}

func TestTimeoutDiagnosticBoundsLongUTF8Lines(t *testing.T) {
	var buffer strings.Builder
	FailureTail(&buffer, "panic: test timed out after 1s\nrunning tests:\n\tTestHang (1s)\n\n"+strings.Repeat(strings.Repeat("长", 500)+"tail\n", 100)+"FAIL\n")
	got := buffer.String()
	if len(got) >= 4096 || !utf8.ValidString(got) || !strings.Contains(got, "tail\n") || !strings.Contains(got, "FAIL\n") {
		t.Fatalf("timeout excerpt is not bounded, UTF-8-safe or useful: %d bytes", len(got))
	}
}

func TestTimeoutDiagnosticWithLateHeader(t *testing.T) {
	var buffer strings.Builder
	FailureTail(&buffer, strings.Repeat("earlier\n", 100)+"panic: test timed out after 1s\nrunning tests:\n\tTestHang (1s)\nFAIL\n")
	got := buffer.String()
	if strings.Count(got, "panic: test timed out") != 1 || !strings.Contains(got, "TestHang") || strings.Contains(got, "\nearlier\n") {
		t.Fatalf("late header lost or unrelated output retained: %q", got)
	}
}

func TestShardSummaryCapsOutput(t *testing.T) {
	if got := ShardSummary(nil); got != "none" {
		t.Fatalf("empty = %q", got)
	}
	small := []string{"a", "b", "c"}
	if got := ShardSummary(small); got != "a, b, c" {
		t.Fatalf("small = %q", got)
	}
	many := make([]string, 20)
	for i := range many {
		many[i] = "pkg-" + string(rune('a'+i))
	}
	got := ShardSummary(many)
	want := "pkg-a, pkg-b, pkg-c, pkg-d, pkg-e (+15 more)"
	if got != want {
		t.Fatalf("many = %q, want %q", got, want)
	}
}

func TestImpactAndTargetedProofSummaries(t *testing.T) {
	var buf strings.Builder
	VerifiedWithProvenance(&buf, "impact:6/300", "abcdef123456", "go", "mixed", "0dbcfe57e799", 4, 2)
	wantMixed := "verified: impact:6/300 @ tree abcdef1234 (runner=go, source=mixed, baseline=0dbcfe57e7, ran=4, reused=2)\n"
	if buf.String() != wantMixed {
		t.Fatalf("mixed = %q, want %q", buf.String(), wantMixed)
	}

	buf.Reset()
	VerifiedWithProvenance(&buf, "all", "abcdef123456", "go", "executed", "0dbcfe57e799", 0, 0)
	wantAll := "verified: all @ tree abcdef1234 (runner=go, source=executed)\n"
	if buf.String() != wantAll {
		t.Fatalf("all = %q, want %q", buf.String(), wantAll)
	}

	buf.Reset()
	ReusedWithProvenance(&buf, "impact:6/300", "abcdef123456", "go", "reused", "0dbcfe57e799", 0, 6)
	wantReused := "reused: impact:6/300 @ tree abcdef1234 (not rerun; runner=go; source=reused, baseline=0dbcfe57e7, ran=0, reused=6)\n"
	if buf.String() != wantReused {
		t.Fatalf("reused = %q, want %q", buf.String(), wantReused)
	}

	buf.Reset()
	TargetedWithProof(&buf, "./pkg/a", "abcdef123456", 1)
	if !strings.Contains(buf.String(), "targeted pass (no stop-gate receipt): ./pkg/a @ tree abcdef1234 (proof saved: 1 unit)\n") {
		t.Fatalf("targeted 1 = %q", buf.String())
	}

	buf.Reset()
	TargetedWithProof(&buf, "./pkg/...", "abcdef123456", 3)
	if !strings.Contains(buf.String(), "(proof saved: 3 units)\n") {
		t.Fatalf("targeted 3 = %q", buf.String())
	}

	buf.Reset()
	Targeted(&buf, "./pkg/a", "abcdef123456")
	if strings.Contains(buf.String(), "proof saved") {
		t.Fatalf("targeted 0 must not mention proof saved: %q", buf.String())
	}

	buf.Reset()
	VerifiedWithSkipped(&buf, "all", "abcdef123456", "go", "executed", "", 0, 0, 1)
	if want := "verified: all @ tree abcdef1234 (runner=go, source=executed, skipped_modules=1)\n"; buf.String() != want {
		t.Fatalf("verified skipped = %q, want %q", buf.String(), want)
	}

	buf.Reset()
	ReusedWithSkipped(&buf, "impact:2/5", "abcdef123456", "go", "reused", "0dbcfe57e799", 0, 2, 2)
	if want := "reused: impact:2/5 @ tree abcdef1234 (not rerun; runner=go; source=reused, baseline=0dbcfe57e7, ran=0, reused=2, skipped_modules=2)\n"; buf.String() != want {
		t.Fatalf("reused skipped = %q, want %q", buf.String(), want)
	}

	buf.Reset()
	SkippedModulesNote(&buf, []string{"desktop-native (requires windows)"})
	if want := "[NOTE] skipped go module(s): desktop-native (requires windows)\n"; buf.String() != want {
		t.Fatalf("note = %q, want %q", buf.String(), want)
	}
}
