package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func initStatsRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return repo
}

func TestInspectStatsBrokenConfigAndReadOnly(t *testing.T) {
	runTestParallel(t)
	repo := initStatsRepo(t)
	gd := filepath.Join(repo, ".git")
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[future]\nunknown_key = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Absent stats.
	empty := InspectStats(Options{ExplicitCwd: repo})
	if empty.ExitCode != 0 {
		t.Fatalf("unexpected empty error: %+v", empty)
	}
	emptyOut := strings.Join(empty.Lines, "\n")
	if !strings.Contains(emptyOut, "none recorded") || !strings.Contains(emptyOut, "not acceptance evidence") {
		t.Fatalf("unexpected empty output:\n%s", emptyOut)
	}

	// Record sample stats.
	if err := storage.RecordRunStats(storage.RunStatsPath(gd), storage.RunStatsEntry{
		TS:               "2026-12-29T01:02:03Z",
		Strategy:         storage.RunStrategyImpactMixed,
		Outcome:          storage.RunOutcomePassed,
		Runner:           "go",
		DurationMS:       250,
		PhaseMS:          storage.RunPhaseMS{GitHash: 15, Probe: 35, Select: 10, Exec: 190},
		Planned:          4,
		Executed:         2,
		Reused:           2,
		TotalTestable:    10,
		FallbackCategory: "",
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.RecordRunStats(storage.RunStatsPath(gd), storage.RunStatsEntry{
		TS:               "2026-12-29T01:03:00Z",
		Strategy:         storage.RunStrategyFullExecuted,
		Outcome:          storage.RunOutcomeBlocked,
		Runner:           "go",
		DurationMS:       400,
		PhaseMS:          storage.RunPhaseMS{GitHash: 20, Probe: 40, Select: 5, Exec: 335},
		Planned:          10,
		Executed:         10,
		Reused:           0,
		TotalTestable:    10,
		FallbackCategory: storage.FallbackSharedPath,
	}); err != nil {
		t.Fatal(err)
	}

	statsPath := storage.RunStatsPath(gd)
	before, err := os.ReadFile(statsPath)
	if err != nil {
		t.Fatal(err)
	}

	res := InspectStats(Options{ExplicitCwd: repo})
	if res.ExitCode != 0 {
		t.Fatalf("InspectStats failed on broken .dfs.toml: %+v", res)
	}
	out := strings.Join(res.Lines, "\n")
	for _, needle := range []string{
		"read-only diagnostic; not acceptance evidence",
		"runs=2 passed=1 blocked=1 canceled=0 timed_out=0",
		"impact=50.0%",
		"unit_reuse=14.3%",
		"impact_mixed=1",
		"full_executed=1",
		"planned=14 executed=12 reused=2",
		"shared_path=1",
		"git_hash=15ms probe=35ms select=10ms exec=190ms",
	} {
		if !strings.Contains(out, needle) {
			t.Errorf("InspectStats output missing %q:\n%s", needle, out)
		}
	}

	after, err := os.ReadFile(statsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("InspectStats mutated dfs-run-stats.json")
	}
	for _, rel := range []string{".git/dfs-state.json", ".git/dfs-run-progress.json", ".git/dfs-run-last-pass.json"} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("InspectStats created %s", rel)
		}
	}

	// Corrupt stats file is ignored read-only (never removed/overwritten).
	corrupt := "{corrupt-stats"
	if err := os.WriteFile(statsPath, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	resCorrupt := InspectStats(Options{ExplicitCwd: repo})
	if resCorrupt.ExitCode != 0 || !strings.Contains(strings.Join(resCorrupt.Lines, "\n"), "unreadable or oversize") {
		t.Fatalf("unexpected corrupt InspectStats: %+v", resCorrupt)
	}
	stillCorrupt, err := os.ReadFile(statsPath)
	if err != nil || string(stillCorrupt) != corrupt {
		t.Fatalf("InspectStats mutated corrupt stats file: err=%v body=%q", err, stillCorrupt)
	}
}
