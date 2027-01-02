package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestRunStatsEndToEndContract(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, t.TempDir())
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/e2estats\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, "ok_test.go"), "package e2estats\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\nreuse_full = true\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "feat: add sample test")

	gd := filepath.Join(repo, ".git")
	eventsPath := filepath.Join(gd, storage.CLIEventsFileName)
	statsPath := filepath.Join(gd, storage.RunStatsFileName)

	// Seed an anomaly in dfs-cli-events.jsonl.
	sentinelDetail := "sentinel cleanup anomaly must survive 60 runs"
	if err := storage.AppendCLIEvent(eventsPath, storage.CLIEvent{
		Timestamp: "2026-12-29T00:00:00Z",
		Severity:  storage.CLIEventSeverityError,
		Kind:      storage.CLIEventCleanupIncomplete,
		Command:   "run",
		Version:   "5.2.2",
		Detail:    sentinelDetail,
	}); err != nil {
		t.Fatal(err)
	}
	beforeEvents, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}

	// (a) 60 routine runs must NOT evict any anomaly in dfs-cli-events.jsonl,
	// and (b) dfs-run-stats.json must stay <= 64 KiB with recent capped at 32.
	secretKey := "DFS_E2E_STATS_SECRET_KEY"
	secretVal := "ULTRA_SECRET_VALUE_98765"
	env := map[string]string{secretKey: secretVal}
	for i := 0; i < 60; i++ {
		runCLI(t, repo, 0, []string{"run"}, withEnv(env))
	}

	afterEvents, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterEvents) != string(beforeEvents) {
		t.Fatalf("dfs-cli-events.jsonl changed during 60 runs:\nbefore=%s\nafter=%s", beforeEvents, afterEvents)
	}
	eventsRes := runCLI(t, repo, 0, []string{"inspect", "--events"})
	requireContains(t, eventsRes.Stdout, sentinelDetail, "anomaly survived 60 runs")

	statsInfo, err := os.Stat(statsPath)
	if err != nil {
		t.Fatal(err)
	}
	if statsInfo.Size() > storage.RunStatsMaxBytes {
		t.Fatalf("dfs-run-stats.json size %d exceeds %d", statsInfo.Size(), storage.RunStatsMaxBytes)
	}
	rawStats, err := os.ReadFile(statsPath)
	if err != nil {
		t.Fatal(err)
	}
	var rec storage.RunStatsRecord
	if err := json.Unmarshal(rawStats, &rec); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if rec.TotalRuns != 60 || len(rec.Recent) != storage.RunStatsMaxRecent {
		t.Fatalf("unexpected stats totals: total=%d recent=%d", rec.TotalRuns, len(rec.Recent))
	}

	// (c) Zero env secrets/names/raw args/paths leaked in stats JSON or inspect --stats.
	beforeStatus := runGit(t, repo, "status", "--porcelain").Stdout
	inspectRes := runCLI(t, repo, 0, []string{"inspect", "--stats"})
	for _, banned := range []string{secretKey, secretVal, repo, filepath.ToSlash(repo), "go test ./..."} {
		if strings.Contains(string(rawStats), banned) {
			t.Fatalf("dfs-run-stats.json leaked %q:\n%s", banned, rawStats)
		}
		if strings.Contains(inspectRes.Stdout, banned) {
			t.Fatalf("inspect --stats leaked %q:\n%s", banned, inspectRes.Stdout)
		}
	}
	requireContains(t, inspectRes.Stdout, "not acceptance evidence", "read-only disclaimer")
	requireContains(t, inspectRes.Stdout, "git_hash=", "phase timing")
	requireContains(t, inspectRes.Stdout, "exec=", "exec phase timing")

	// (d) inspect --stats is strictly read-only and absent from receipt --markdown.
	if afterStatus := runGit(t, repo, "status", "--porcelain").Stdout; afterStatus != beforeStatus {
		t.Fatalf("inspect --stats mutated worktree: %q -> %q", beforeStatus, afterStatus)
	}
	afterStats, err := os.ReadFile(statsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterStats) != string(rawStats) {
		t.Fatal("inspect --stats mutated dfs-run-stats.json")
	}
	mdReceipt := runCLI(t, repo, 0, []string{"receipt", "--markdown"})
	for _, banned := range []string{"dfs-run-stats", "inspect --stats", "Run stats", "phase("} {
		if strings.Contains(mdReceipt.Stdout, banned) {
			t.Fatalf("receipt --markdown leaked %q:\n%s", banned, mdReceipt.Stdout)
		}
	}

	// (e) Corrupt dfs-run-stats.json never blocks `run` or `check --mode stop`.
	writeFile(t, statsPath, "{not valid json!!!")
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"})
	runCLI(t, repo, 0, []string{"run"})
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"})

	recovered, status := storage.LoadRunStatsStatus(statsPath)
	if status != storage.RunStatsOK || recovered.TotalRuns != 1 || recovered.Passed != 1 {
		t.Fatalf("expected clean reset after corrupt stats: status=%v rec=%+v", status, recovered)
	}
}
