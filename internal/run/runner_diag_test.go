package run

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func TestCheckUnmatchedDiffRunner(t *testing.T) {
	runTestParallel(t)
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

	// Untracked local cache/db artifacts are ignored.
	untrackedArtifacts := []testplan.Change{
		{Code: "??", Rel: "data/local.db"},
		{Code: "??", Rel: "data/local.db-wal"},
		{Code: "??", Rel: "app.sqlite3"},
		{Code: "??", Rel: "debug.log"},
		{Code: "??", Rel: ".dfs/handoff.md"},
	}
	if note := checkUnmatchedDiffRunner(repo, "5.3.0", "go", untrackedArtifacts); note != "" {
		t.Fatalf("untracked artifacts should not emit note: %q", note)
	}
	if evs := storage.LoadCLIEvents(storage.CLIEventsPath(gitDir)); len(evs) != 1 {
		t.Fatalf("untracked artifacts should not append events: %+v", evs)
	}

	// Tracked modification of .db still emits warning.
	if note := checkUnmatchedDiffRunner(repo, "5.3.0", "go", []testplan.Change{{Code: "M", Rel: "data/local.db"}}); note == "" {
		t.Fatal("tracked .db modification should still trigger unmatched_diff_runner")
	}
	// Untracked real source file still emits warning.
	if note := checkUnmatchedDiffRunner(repo, "5.3.0", "go", []testplan.Change{{Code: "??", Rel: "android/New.kt"}}); note == "" {
		t.Fatal("untracked .kt source should still trigger unmatched_diff_runner")
	}
}

func TestRecordOutputSNRFallback(t *testing.T) {
	runTestParallel(t)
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
