package output

import (
	"strings"
	"testing"
	"time"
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
