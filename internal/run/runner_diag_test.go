package run

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/internal/storage"
	"github.com/ROM4n2/defensive-cli/internal/testplan"
)

func TestCheckUnmatchedDiffRunner(t *testing.T) {
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	gitDir := filepath.Join(repo, ".git")

	// Matching Go file produces no note and no event.
	if note := checkUnmatchedDiffRunner(repo, "5.2.1-dev", "go", []testplan.Change{{Code: "M", Rel: "cmd/app/main.go"}}); note != "" {
		t.Fatalf("unexpected note for matching Go diff: %q", note)
	}
	if evs := storage.LoadCLIEvents(storage.CLIEventsPath(gitDir)); len(evs) != 0 {
		t.Fatalf("unexpected events for matching Go diff: %+v", evs)
	}

	// Non-Go Kotlin-only change emits warn event and 1-line note.
	note := checkUnmatchedDiffRunner(repo, "5.2.1-dev", "go", []testplan.Change{
		{Code: "M", Rel: "android/App.kt"},
		{Code: "M", Rel: "android/Main.kt"},
	})
	if !strings.Contains(note, "no go files changed") || !strings.Contains(note, "runner=go") {
		t.Fatalf("unexpected note: %q", note)
	}
	evs := storage.LoadCLIEvents(storage.CLIEventsPath(gitDir))
	if len(evs) != 1 || evs[0].Kind != storage.CLIEventUnmatchedDiffRunner || evs[0].Severity != storage.CLIEventSeverityWarn {
		t.Fatalf("unexpected events: %+v", evs)
	}
	if !strings.Contains(evs[0].Detail, ".kt") {
		t.Fatalf("detail missing extension summary: %q", evs[0].Detail)
	}

	// Custom runner never emits unmatched_diff_runner.
	if note := checkUnmatchedDiffRunner(repo, "5.2.1-dev", "custom", []testplan.Change{{Code: "M", Rel: "a.kt"}}); note != "" {
		t.Fatalf("custom runner should not emit note: %q", note)
	}
}

func TestRecordOutputSNRFallback(t *testing.T) {
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	recordOutputSNRFallback(repo, "5.2.1-dev", "go", "[NOTE] Go event output withheld: incomplete or invalid event stream\n")
	evs := storage.LoadCLIEvents(storage.CLIEventsPath(filepath.Join(repo, ".git")))
	if len(evs) != 1 || evs[0].Kind != storage.CLIEventOutputSNRFallback || evs[0].Severity != storage.CLIEventSeverityWarn {
		t.Fatalf("unexpected events: %+v", evs)
	}
}
