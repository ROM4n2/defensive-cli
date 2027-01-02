package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIEventsEndToEndContract(t *testing.T) {
	e2eParallel(t)
	// 1. Unknown .dfs.toml key emits version hint, records config_version_mismatch,
	//    and `inspect --events` reads it even though .dfs.toml fails to parse.
	repoUnknown := initRepo(t, t.TempDir())
	writeFile(t, filepath.Join(repoUnknown, "go.mod"), "module example.com/e2emismatch\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repoUnknown, ".dfs.toml"), "[tests]\nfuture_option = true\n")
	ver := strings.TrimSpace(runCLI(t, repoUnknown, 0, []string{"--version"}).Stdout)
	resRun := runCLI(t, repoUnknown, 1, []string{"run"})
	requireContains(t, resRun.Stderr, ver, "version hint in [NEXT]")
	requireContains(t, resRun.Stderr, "uses newer keys", "version mismatch guidance")

	beforeStatus := runGit(t, repoUnknown, "status", "--porcelain").Stdout
	resEvents := runCLI(t, repoUnknown, 0, []string{"inspect", "--events"})
	requireContains(t, resEvents.Stdout, "config_version_mismatch", "recorded mismatch event")
	requireContains(t, resEvents.Stdout, "future_option", "unknown key detail")
	if afterStatus := runGit(t, repoUnknown, "status", "--porcelain").Stdout; afterStatus != beforeStatus {
		t.Fatalf("inspect --events mutated worktree: %q -> %q", beforeStatus, afterStatus)
	}

	// 2. Impact fallback emits impact_fallback -> terminal `receipt` shows notice
	//    while `receipt --markdown` strictly omits local CLI friction.
	repoImpact := initRepo(t, t.TempDir())
	writeFile(t, filepath.Join(repoImpact, "go.mod"), "module example.com/e2eimpact\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repoImpact, "ok_test.go"), "package e2eimpact\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")
	writeFile(t, filepath.Join(repoImpact, ".dfs.toml"), "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n\n[tests.impact]\nenabled = true\n")
	runGit(t, repoImpact, "add", "-A")
	runGit(t, repoImpact, "commit", "-m", "feat: add sample test")

	runCLI(t, repoImpact, 0, []string{"run"})
	termReceipt := runCLI(t, repoImpact, 0, []string{"receipt"})
	requireContains(t, termReceipt.Stdout, "CLI notices", "terminal receipt notices")
	requireContains(t, termReceipt.Stdout, "impact_fallback", "impact_fallback event in terminal receipt")

	mdReceipt := runCLI(t, repoImpact, 0, []string{"receipt", "--markdown"})
	for _, banned := range []string{"CLI notices", "impact_fallback", "inspect --events"} {
		if strings.Contains(mdReceipt.Stdout, banned) {
			t.Fatalf("receipt --markdown leaked %q:\n%s", banned, mdReceipt.Stdout)
		}
	}

	// 3. Corrupt JSONL line does not break `receipt` or `inspect --events`.
	eventsPath := filepath.Join(repoImpact, ".git", "dfs-cli-events.jsonl")
	f, err := os.OpenFile(eventsPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{corrupt truncated line\n"); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	termAfterCorrupt := runCLI(t, repoImpact, 0, []string{"receipt"})
	requireContains(t, termAfterCorrupt.Stdout, "CLI notices", "receipt tolerates corrupt JSONL")
	inspectAfterCorrupt := runCLI(t, repoImpact, 0, []string{"inspect", "--events"})
	requireContains(t, inspectAfterCorrupt.Stdout, "impact_fallback", "inspect --events skips corrupt JSONL")

	// 4. Old-version and expired (>7d) events stay in inspect --events but do
	//    not clutter `dfs-cli receipt` CLI notices.
	repoOld := initRepo(t, t.TempDir())
	writeFile(t, filepath.Join(repoOld, "go.mod"), "module example.com/e2eold\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repoOld, "ok_test.go"), "package e2eold\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")
	runGit(t, repoOld, "add", "-A")
	runGit(t, repoOld, "commit", "-m", "feat: init")
	oldEventsPath := filepath.Join(repoOld, ".git", "dfs-cli-events.jsonl")
	oldLines := strings.Join([]string{
		`{"timestamp":"2026-12-29T00:00:00Z","kind":"heartbeat_stalled","command":"run","version":"5.1.0","detail":"stale version"}`,
		`{"timestamp":"2020-01-01T00:00:00Z","kind":"slow_check","command":"check","version":"","detail":"expired timestamp"}`,
	}, "\n") + "\n"
	writeFile(t, oldEventsPath, oldLines)
	oldReceipt := runCLI(t, repoOld, 0, []string{"receipt"})
	if strings.Contains(oldReceipt.Stdout, "CLI notices") {
		t.Fatalf("expected stale/expired events omitted from receipt CLI notices:\n%s", oldReceipt.Stdout)
	}
	oldInspect := runCLI(t, repoOld, 0, []string{"inspect", "--events"})
	requireContains(t, oldInspect.Stdout, "heartbeat_stalled", "inspect --events retains full history")
	requireContains(t, oldInspect.Stdout, "slow_check", "inspect --events retains expired history")
}
