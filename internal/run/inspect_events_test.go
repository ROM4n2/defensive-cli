package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestInspectEventsWorksWithBrokenConfigAndIsReadOnly(t *testing.T) {
	runTestParallel(t)
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	// Write a broken/unknown-key .dfs.toml that would fail config.Load.
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[future]\nunknown_key = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gd := filepath.Join(repo, ".git")

	// Empty events state.
	empty := InspectEvents(Options{ExplicitCwd: repo})
	if empty.ExitCode != 0 || !strings.Contains(strings.Join(empty.Lines, "\n"), "none recorded") {
		t.Fatalf("unexpected empty InspectEvents: %+v", empty)
	}

	// Write one valid event and one corrupt line.
	if err := storage.AppendCLIEvent(storage.CLIEventsPath(gd), storage.CLIEvent{
		Timestamp: "2026-12-25T00:02:00Z",
		Severity:  storage.CLIEventSeverityWarn,
		Kind:      storage.CLIEventConfigVersionMismatch,
		Command:   "run",
		Version:   "5.0.1",
		Detail:    "unknown section [future]",
	}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(storage.CLIEventsPath(gd), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{corrupt\n")
	_ = f.Close()

	res := InspectEvents(Options{ExplicitCwd: repo})
	if res.ExitCode != 0 {
		t.Fatalf("InspectEvents failed on broken .dfs.toml: %+v", res)
	}
	joined := strings.Join(res.Lines, "\n")
	if !strings.Contains(joined, "[warn] config_version_mismatch") || !strings.Contains(joined, "unknown section [future]") {
		t.Fatalf("missing recorded event with severity in InspectEvents output:\n%s", joined)
	}

	// Must not create any receipt or progress files.
	for _, rel := range []string{".git/dfs-state.json", ".git/dfs-run-progress.json", ".git/dfs-run-last-pass.json"} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("InspectEvents wrote %s", rel)
		}
	}
}
