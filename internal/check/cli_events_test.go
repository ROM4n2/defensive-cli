package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func initCleanCheckRepo(t *testing.T) (string, string) {
	t.Helper()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.com"},
		{"add", "."},
		{"commit", "-q", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return repo, filepath.Join(repo, ".git")
}

func TestCheckSlowThresholdAndUnwritableEvents(t *testing.T) {
	if SlowCheckThreshold != 2*time.Second {
		t.Fatalf("SlowCheckThreshold = %v, want 2s", SlowCheckThreshold)
	}

	repo, gitDir := initCleanCheckRepo(t)
	eventsPath := storage.CLIEventsPath(gitDir)

	// Normal fast PreCommit and Stop must NOT emit slow_check.
	if res := PreCommit(Options{ExplicitCwd: repo, Version: "5.0.1"}); res.ExitCode != 0 {
		t.Fatalf("unexpected PreCommit failure: %+v", res)
	}
	if res := Stop(Options{ExplicitCwd: repo, Version: "5.0.1"}); res.ExitCode != 0 || !res.Allowed {
		t.Fatalf("unexpected Stop failure: %+v", res)
	}
	if got := storage.LoadCLIEvents(eventsPath); len(got) != 0 {
		t.Fatalf("fast checks emitted unexpected events: %+v", got)
	}

	// Exercise the real PreCommit/Stop defer wiring with threshold lowered to 0.
	prev := slowCheckThreshold
	slowCheckThreshold = 0
	defer func() { slowCheckThreshold = prev }()

	if res := PreCommit(Options{ExplicitCwd: repo, Version: "5.0.1"}); res.ExitCode != 0 {
		t.Fatalf("PreCommit failed with lowered threshold: %+v", res)
	}
	if res := Stop(Options{ExplicitCwd: repo, Version: "5.0.1"}); res.ExitCode != 0 || !res.Allowed {
		t.Fatalf("Stop failed with lowered threshold: %+v", res)
	}
	events := storage.LoadCLIEvents(eventsPath)
	seenPreCommit := false
	seenStop := false
	for _, ev := range events {
		if ev.Kind == storage.CLIEventSlowCheck && ev.Command == "check" {
			if strings.HasPrefix(ev.Detail, "pre-commit took ") {
				seenPreCommit = true
			}
			if strings.HasPrefix(ev.Detail, "stop took ") {
				seenStop = true
			}
		}
	}
	if !seenPreCommit || !seenStop {
		t.Fatalf("expected slow_check from both PreCommit and Stop defers, got %+v", events)
	}

	// Replace events file with a directory so AppendCLIEvent fails deterministically;
	// neither PreCommit nor Stop may change its 0/allow verdict.
	if err := os.Remove(eventsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(eventsPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if res := PreCommit(Options{ExplicitCwd: repo, Version: "5.0.1"}); res.ExitCode != 0 {
		t.Fatalf("unwritable event path altered PreCommit verdict: %+v", res)
	}
	if res := Stop(Options{ExplicitCwd: repo, Version: "5.0.1"}); res.ExitCode != 0 || !res.Allowed {
		t.Fatalf("unwritable event path altered Stop verdict: %+v", res)
	}
}

func TestCheckConfigUnknownKeyEmitsEvent(t *testing.T) {
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests]\nfuture_key = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := Stop(Options{ExplicitCwd: repo, Version: "5.0.1"})
	if res.ExitCode != 1 || !res.ConfigUnknownKey {
		t.Fatalf("expected ConfigUnknownKey=true, got %+v", res)
	}
	events := storage.LoadCLIEvents(storage.CLIEventsPath(filepath.Join(repo, ".git")))
	if len(events) != 1 || events[0].Kind != storage.CLIEventConfigVersionMismatch {
		t.Fatalf("expected config_version_mismatch event, got %+v", events)
	}
}

func nonSlowCheckEvents(events []storage.CLIEvent) []storage.CLIEvent {
	filtered := make([]storage.CLIEvent, 0, len(events))
	for _, ev := range events {
		if ev.Kind == storage.CLIEventSlowCheck {
			continue
		}
		filtered = append(filtered, ev)
	}
	return filtered
}

func TestCheckStopLegacyReceiptEmitsDegradedEvent(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.name", "T")
	runGit("config", "user.email", "t@example.invalid")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-qm", "seed")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree, ok := git.WorktreeTreeHashForRoot(repo)
	if !ok {
		t.Fatal("cannot compute tree hash")
	}
	gitDir := filepath.Join(repo, ".git")
	if err := storage.Save(storage.StatePath(gitDir), storage.Record{
		TreeHash: tree, Target: "all", VerifiedAt: "2026-12-20T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	eventsPath := storage.CLIEventsPath(gitDir)
	res := Stop(Options{ExplicitCwd: repo, Version: "5.2.1-dev"})
	if res.ExitCode != 0 || !res.Allowed || res.Status != StatusPass {
		t.Fatalf("legacy valid receipt must still pass Stop, got %+v", res)
	}
	events := storage.LoadCLIEvents(eventsPath)
	nonSlow := nonSlowCheckEvents(events)
	if len(nonSlow) != 1 || nonSlow[0].Kind != storage.CLIEventReceiptDegraded || nonSlow[0].Severity != storage.CLIEventSeverityWarn {
		t.Fatalf("expected receipt_degraded warn event, got nonSlow=%+v raw=%+v", nonSlow, events)
	}

	// Simulate high-load slow_check co-emission deterministically.
	if err := os.Remove(eventsPath); err != nil {
		t.Fatal(err)
	}
	prev := slowCheckThreshold
	slowCheckThreshold = -1
	defer func() { slowCheckThreshold = prev }()

	res = Stop(Options{ExplicitCwd: repo, Version: "5.2.1-dev"})
	if res.ExitCode != 0 || !res.Allowed || res.Status != StatusPass {
		t.Fatalf("legacy valid receipt must still pass Stop with slow_check, got %+v", res)
	}
	events = storage.LoadCLIEvents(eventsPath)
	seenSlow := false
	for _, ev := range events {
		if ev.Kind == storage.CLIEventSlowCheck {
			seenSlow = true
			break
		}
	}
	if !seenSlow {
		t.Fatalf("expected co-emitted slow_check event, got %+v", events)
	}
	nonSlow = nonSlowCheckEvents(events)
	if len(nonSlow) != 1 || nonSlow[0].Kind != storage.CLIEventReceiptDegraded || nonSlow[0].Severity != storage.CLIEventSeverityWarn {
		t.Fatalf("expected receipt_degraded warn event alongside slow_check, got nonSlow=%+v raw=%+v", nonSlow, events)
	}
}
