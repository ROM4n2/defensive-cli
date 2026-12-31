package receiptview

import (
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestShowCLIEventsTerminalOnlyNotMarkdown(t *testing.T) {
	repo := receiptRepo(t)
	receiptSave(t, repo, storage.Record{
		TreeHash: receiptTree(t, repo), Target: "all",
		VerifiedAt: "2026-12-25T00:00:00+00:00",
	})
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}

	// Before any events exist, capture baseline terminal output.
	baseline := Show(Options{ExplicitCwd: repo})
	if baseline.ExitCode != 0 {
		t.Fatalf("baseline failed: %+v", baseline)
	}
	if strings.Contains(baseline.Text, "CLI notices") {
		t.Fatalf("baseline unexpectedly had CLI notices:\n%s", baseline.Text)
	}

	fixedNow := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return fixedNow }

	// Append a CLI event matching current version and within TTL.
	if err := storage.AppendCLIEvent(storage.CLIEventsPath(gitDir), storage.CLIEvent{
		Timestamp: "2026-12-25T00:01:00Z",
		Kind:      storage.CLIEventImpactFallback,
		Command:   "run",
		Version:   "5.3.0",
		Detail:    "missing baseline triggered full fallback",
	}); err != nil {
		t.Fatal(err)
	}

	term := Show(Options{ExplicitCwd: repo, Markdown: false, Version: "5.3.0", Now: nowFn})
	if term.ExitCode != 0 {
		t.Fatalf("terminal receipt failed: %+v", term)
	}
	wantNotice := "CLI notices: 1 event(s), latest=impact_fallback — run `dfs-cli inspect --events`"
	if !strings.Contains(term.Text, wantNotice) {
		t.Fatalf("terminal receipt missing compact CLI notices line %q:\n%s", wantNotice, term.Text)
	}
	if strings.Contains(term.Text, "missing baseline triggered full fallback") {
		t.Fatalf("terminal receipt should keep details in inspect --events:\n%s", term.Text)
	}

	md := Show(Options{ExplicitCwd: repo, Markdown: true, Version: "5.3.0", Now: nowFn})
	if md.ExitCode != 0 {
		t.Fatalf("markdown receipt failed: %+v", md)
	}
	if strings.Contains(md.Text, "CLI notices") || strings.Contains(md.Text, "missing baseline") || strings.Contains(md.Text, "impact_fallback") {
		t.Fatalf("markdown receipt leaked CLI events:\n%s", md.Text)
	}

	// Old version or expired (>7d) events are filtered out of receipt CLI notices.
	if err := storage.AppendCLIEvent(storage.CLIEventsPath(gitDir), storage.CLIEvent{
		Timestamp: "2026-12-25T12:00:00Z",
		Kind:      storage.CLIEventHeartbeatStalled,
		Command:   "run",
		Version:   "5.1.0",
		Detail:    "old version stall",
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.AppendCLIEvent(storage.CLIEventsPath(gitDir), storage.CLIEvent{
		Timestamp: "2026-12-10T00:00:00Z",
		Kind:      storage.CLIEventSlowCheck,
		Command:   "check",
		Version:   "5.3.0",
		Detail:    "expired slow check",
	}); err != nil {
		t.Fatal(err)
	}
	filtered := Show(Options{ExplicitCwd: repo, Markdown: false, Version: "5.3.0", Now: nowFn})
	if !strings.Contains(filtered.Text, wantNotice) {
		t.Fatalf("expected only 1 active current-version event:\n%s", filtered.Text)
	}
	afterAllExpired := Show(Options{ExplicitCwd: repo, Markdown: false, Version: "5.3.0", Now: func() time.Time { return fixedNow.Add(10 * 24 * time.Hour) }})
	if strings.Contains(afterAllExpired.Text, "CLI notices") {
		t.Fatalf("expected expired events omitted from receipt:\n%s", afterAllExpired.Text)
	}
	upgraded := Show(Options{ExplicitCwd: repo, Markdown: false, Version: "5.4.0", Now: nowFn})
	if strings.Contains(upgraded.Text, "CLI notices") {
		t.Fatalf("expected previous-version events omitted after upgrade:\n%s", upgraded.Text)
	}
}
