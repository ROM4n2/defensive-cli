package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCLIEventsRingBufferAndBounds(t *testing.T) {
	dir := t.TempDir()
	path := CLIEventsPath(dir)

	if CLIEventsMaxEntries != 50 {
		t.Fatalf("CLIEventsMaxEntries = %d, want 50", CLIEventsMaxEntries)
	}
	if CLIEventsMaxBytes != 32*1024 {
		t.Fatalf("CLIEventsMaxBytes = %d, want 32768", CLIEventsMaxBytes)
	}
	if CLIEventMaxDetailBytes != 200 {
		t.Fatalf("CLIEventMaxDetailBytes = %d, want 200", CLIEventMaxDetailBytes)
	}

	// Write 55 events with multi-byte UTF-8 detail exceeding 200 bytes.
	longUTF8 := strings.Repeat("测", 80) // 240 bytes UTF-8
	for i := 1; i <= 55; i++ {
		sev := CLIEventSeverityWarn
		if i%2 == 0 {
			sev = CLIEventSeverityError
		}
		err := AppendCLIEvent(path, CLIEvent{
			Timestamp: fmt.Sprintf("2026-12-25T00:00:%02dZ", i%60),
			Severity:  sev,
			Kind:      CLIEventImpactFallback,
			Command:   "run",
			Version:   "5.0.1",
			Detail:    fmt.Sprintf("e%02d %s", i, longUTF8),
		})
		if err != nil {
			t.Fatalf("AppendCLIEvent %d: %v", i, err)
		}
	}

	events := LoadCLIEvents(path)
	if len(events) != CLIEventsMaxEntries {
		t.Fatalf("loaded %d events, want %d", len(events), CLIEventsMaxEntries)
	}
	if !strings.HasPrefix(events[0].Detail, "e06 ") {
		t.Fatalf("oldest kept event = %q, want prefix 'e06 '", events[0].Detail)
	}
	if !strings.HasPrefix(events[len(events)-1].Detail, "e55 ") {
		t.Fatalf("newest kept event = %q, want prefix 'e55 '", events[len(events)-1].Detail)
	}
	if events[0].Severity != CLIEventSeverityError || events[len(events)-1].Severity != CLIEventSeverityWarn {
		t.Fatalf("unexpected severities: oldest=%q newest=%q", events[0].Severity, events[len(events)-1].Severity)
	}
	for i, ev := range events {
		if len(ev.Detail) > CLIEventMaxDetailBytes {
			t.Fatalf("event %d detail length %d exceeds %d", i, len(ev.Detail), CLIEventMaxDetailBytes)
		}
		if !utf8.ValidString(ev.Detail) {
			t.Fatalf("event %d detail is not valid UTF-8: %q", i, ev.Detail)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > CLIEventsMaxBytes {
		t.Fatalf("file size %d exceeds %d", info.Size(), CLIEventsMaxBytes)
	}
}

func TestCLIEventsSkipsCorruptAndUnknownLines(t *testing.T) {
	dir := t.TempDir()
	path := CLIEventsPath(dir)
	raw := strings.Join([]string{
		`{"timestamp":"2026-12-25T00:00:01Z","kind":"impact_fallback","command":"run","version":"5.0.1","detail":"first"}`,
		`{truncated json`,
		`{"timestamp":"2026-12-25T00:00:02Z","kind":"not_whitelisted","command":"run","version":"5.0.1","detail":"drop"}`,
		``,
		`{"timestamp":"2026-12-25T00:00:03Z","kind":"slow_check","command":"check","version":"5.0.1","detail":"second"}`,
		`not json at all`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	events := LoadCLIEvents(path)
	if len(events) != 2 {
		t.Fatalf("loaded %d events, want 2: %+v", len(events), events)
	}
	if events[0].Detail != "first" || events[1].Detail != "second" {
		t.Fatalf("unexpected events: %+v", events)
	}

	// Reject unknown event kind on AppendCLIEvent.
	if err := AppendCLIEvent(path, CLIEvent{Kind: "arbitrary_kind", Command: "run"}); err == nil {
		t.Fatal("expected error for non-whitelisted kind")
	}

	// Unwritable target (existing directory) returns an error instead of panicking.
	badPath := filepath.Join(dir, "dir-as-events-file")
	if err := os.MkdirAll(badPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := AppendCLIEvent(badPath, CLIEvent{Kind: CLIEventSlowCheck, Command: "check"}); err == nil {
		t.Fatal("expected error when events path is a directory")
	}
}

func TestCLIEventsNewKindsAndSeverityNormalization(t *testing.T) {
	dir := t.TempDir()
	path := CLIEventsPath(dir)
	for _, kind := range []string{
		CLIEventHookUpstreamAnomaly,
		CLIEventReceiptDegraded,
		CLIEventUnmatchedDiffRunner,
		CLIEventOutputSNRFallback,
	} {
		if !IsKnownCLIEventKind(kind) {
			t.Fatalf("kind %q should be whitelisted", kind)
		}
		if err := AppendCLIEvent(path, CLIEvent{Kind: kind, Severity: "WARN", Command: "check", Detail: "test"}); err != nil {
			t.Fatalf("AppendCLIEvent(%s): %v", kind, err)
		}
	}
	if err := AppendCLIEvent(path, CLIEvent{Kind: CLIEventSlowCheck, Severity: "bogus", Command: "check", Detail: "norm"}); err != nil {
		t.Fatal(err)
	}
	events := LoadCLIEvents(path)
	if len(events) != 5 {
		t.Fatalf("loaded %d events, want 5", len(events))
	}
	for i := 0; i < 4; i++ {
		if events[i].Severity != CLIEventSeverityWarn {
			t.Fatalf("event %d severity = %q, want warn", i, events[i].Severity)
		}
	}
	if events[4].Severity != "" {
		t.Fatalf("unknown severity should normalize to empty, got %q", events[4].Severity)
	}
}
