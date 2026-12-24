//go:build pi_e2e

package pi

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func candidateDir() string {
	return filepath.Dir(candidateBin)
}

func requirePiRetry(t *testing.T, verdicts []map[string]any, want bool) {
	t.Helper()
	if len(verdicts) != 1 || verdicts[0]["retry"] != want {
		t.Fatalf("verdicts retry = %v, want %v", verdicts, want)
	}
}

func requireSingleGuardCall(t *testing.T, logPath string) {
	t.Helper()
	body, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read guard argv log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "--pi-hook") || strings.Contains(lines[0], "--claude-hook") {
		t.Fatalf("guard invocations = %q, want exactly one --pi-hook call and no fallback", string(body))
	}
}

func TestGoPiStopCleanTreeReturnsClean(t *testing.T) {
	// Mapping #7: bare run on a clean tree leaves worktree clean -> clean, not receipt pass.
	repo := piRepo(t, filepath.Join(t.TempDir(), "valid"), "")
	runCandidate(t, repo, 0, "run")
	if status := runGit(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("expected clean worktree after run, got %q", status)
	}
	before := readState(t, repo)
	res := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), piEnv(candidateDir(), ""), piOptions{})
	requirePiVerdict(t, res, "clean")
	assertCleanVerdict(t, res.verdicts)
	if len(res.calls) != 1 || len(dfsStopEntries(res.events)) != 0 {
		t.Fatalf("clean tree calls=%d entries=%d", len(res.calls), len(dfsStopEntries(res.events)))
	}
	assertPiSettled(t, res.events)
	if after := readState(t, repo); !reflect.DeepEqual(after, before) {
		t.Fatalf("clean stop changed receipt: before=%v after=%v", before, after)
	}
}

func TestGoPiStopDirtyTreeWithMatchingReceiptPasses(t *testing.T) {
	// Mapping #1/#7 distinction: dirty tree + matching receipt is true receipt pass.
	repo := piRepo(t, filepath.Join(t.TempDir(), "dirty-pass"), "")
	writeFile(t, filepath.Join(repo, "dirty.txt"), "value\n")
	runCandidate(t, repo, 0, "run")
	if runGit(t, repo, "status", "--porcelain") == "" {
		t.Fatal("expected dirty worktree for receipt pass scenario")
	}
	before := readState(t, repo)
	assertPiPass(t, repo, filepath.Join(t.TempDir(), "profile"), piEnv(candidateDir(), ""))
	if after := readState(t, repo); !reflect.DeepEqual(after, before) {
		t.Fatalf("receipt changed after passing Pi: before=%v after=%v", before, after)
	}
}

func TestGoPiStopStaleReceiptBlocksAndRecovers(t *testing.T) {
	realEnv := piEnv(candidateDir(), "")
	repo := piRepo(t, filepath.Join(t.TempDir(), "stale"), "")
	runCandidate(t, repo, 0, "run")
	before := readState(t, repo)
	writeFile(t, filepath.Join(repo, "dirty.py"), "X = 1\n")

	res := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), realEnv, piOptions{})
	requirePiVerdict(t, res, "blocked", "3 consecutive blocks")
	requirePiRetry(t, res.verdicts, false)
	if len(res.calls) != 3 {
		t.Fatalf("model calls = %d, want 3", len(res.calls))
	}
	entries := dfsStopEntries(res.events)
	if len(entries) != 2 {
		t.Fatalf("dfs-stop entries = %d, want 2", len(entries))
	}
	requireContains(t, toString(entries[0]["content"]), "attempt 1/3", "first retry content")
	requireContains(t, toString(entries[1]["content"]), "attempt 2/3", "second retry content")
	assertPiSettled(t, res.events)

	after := readState(t, repo)
	if after["tree_hash"] != before["tree_hash"] || after["fail_count"] != float64(3) {
		t.Fatalf("after blocked Pi state = %v, want tree_hash=%v fail_count=3", after, before["tree_hash"])
	}

	runCandidate(t, repo, 0, "run")
	recovered := readState(t, repo)
	if recovered["tree_hash"] != worktreeTreeHash(t, repo) || recovered["fail_count"] != float64(0) {
		t.Fatalf("recovered state = %v, want current tree hash and fail_count=0", recovered)
	}
	assertPiPass(t, repo, filepath.Join(t.TempDir(), "profile-recover"), realEnv)
	if final := readState(t, repo); !reflect.DeepEqual(final, recovered) {
		t.Fatalf("passing Pi changed recovered receipt: %v vs %v", final, recovered)
	}
}

func TestGoPiStopTargetedReceiptBlocksAndRecovers(t *testing.T) {
	realEnv := piEnv(candidateDir(), "")
	repo := piRepo(t, filepath.Join(t.TempDir(), "targeted"), "[gate]\nmax_stop_failures = 1\n")
	writeFile(t, filepath.Join(repo, "dirty.py"), "X = 1\n")
	res := runCandidate(t, repo, 0, "run", "tests/test_sample.py")
	requireContains(t, res.stdout, "targeted pass (no stop-gate receipt): tests/test_sample.py", "targeted run output")
	if stateFileExists(repo) {
		t.Fatal("targeted run must not write a Stop receipt file")
	}

	run := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), realEnv, piOptions{})
	requirePiVerdict(t, run, "blocked", "1 consecutive blocks", "verified=none")
	requirePiRetry(t, run.verdicts, false)
	if len(run.calls) != 1 {
		t.Fatalf("targeted model calls = %d, want 1", len(run.calls))
	}
	if entries := dfsStopEntries(run.events); len(entries) != 0 {
		t.Fatalf("expected no dfs-stop retry entries, got %v", entries)
	}
	assertPiSettled(t, run.events)
	after := readState(t, repo)
	if after["tree_hash"] != "" || after["fail_count"] != float64(1) {
		t.Fatalf("targeted blocked state = %v, want empty tree_hash and fail_count=1", after)
	}

	runCandidate(t, repo, 0, "run")
	assertPiPass(t, repo, filepath.Join(t.TempDir(), "profile-recover"), realEnv)
}

func TestGoPiStopRetryExhaustionBlocks(t *testing.T) {
	realEnv := piEnv(candidateDir(), "")
	repo := piRepo(t, filepath.Join(t.TempDir(), "cap"), "[gate]\nmax_stop_failures = 10\n")
	runCandidate(t, repo, 0, "run")
	before := readState(t, repo)
	writeFile(t, filepath.Join(repo, "dirty.py"), "X = 1\n")

	run := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), realEnv, piOptions{})
	requirePiVerdict(t, run, "blocked", "attempt 4/10")
	requirePiRetry(t, run.verdicts, true)
	if len(run.calls) != 4 {
		t.Fatalf("cap model calls = %d, want 4", len(run.calls))
	}
	if entries := dfsStopEntries(run.events); len(entries) != 3 {
		t.Fatalf("dfs-stop entries = %d, want 3", len(entries))
	}
	assertPiSettled(t, run.events)
	after := readState(t, repo)
	if after["tree_hash"] != before["tree_hash"] || after["fail_count"] != float64(4) {
		t.Fatalf("cap state = %v, want tree_hash=%v fail_count=4", after, before["tree_hash"])
	}
}

func runGuardFaultScenario(t *testing.T, env []string) {
	t.Helper()
	repo := piRepo(t, filepath.Join(t.TempDir(), "repo"), "")
	runCandidate(t, repo, 0, "run")
	before := readState(t, repo)

	res := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), env, piOptions{timeout: faultTimeout})
	requirePiVerdict(t, res, "unavailable", "dfs-cli")
	if len(res.calls) != 1 {
		t.Fatalf("guard fault model calls = %d, want 1", len(res.calls))
	}
	if entries := dfsStopEntries(res.events); len(entries) != 0 {
		t.Fatalf("unavailable verdict must not append retry entries: %v", entries)
	}
	assertPiSettled(t, res.events)
	if after := readState(t, repo); !reflect.DeepEqual(after, before) {
		t.Fatalf("guard fault modified receipt: before=%v after=%v", before, after)
	}

	rec := runPi(t, repo, filepath.Join(t.TempDir(), "profile-recover"), piEnv(candidateDir(), ""), piOptions{})
	if rec.code != 0 || len(rec.calls) != 1 {
		t.Fatalf("recovery Pi code=%d calls=%d, want 0/1", rec.code, len(rec.calls))
	}
	assertCleanVerdict(t, rec.verdicts)
	assertPiSettled(t, rec.events)
	if after := readState(t, repo); !reflect.DeepEqual(after, before) {
		t.Fatalf("recovery clean modified receipt: before=%v after=%v", before, after)
	}
}

func TestGoPiStopGuardFaultExitUnavailable(t *testing.T) {
	runGuardFaultScenario(t, piEnv(shimDir, "exit"))
}

func TestGoPiStopGuardFaultTimeoutUnavailable(t *testing.T) {
	// Must keep the real 10s guard timeout in pi-stop.ts and 30s shim sleep.
	runGuardFaultScenario(t, piEnv(shimDir, "timeout"))
}

func TestGoPiStopGuardFaultMissingUnavailable(t *testing.T) {
	runGuardFaultScenario(t, piMissingEnv())
}

func TestGoPiStopGuardFaultBadJSONUnavailable(t *testing.T) {
	runGuardFaultScenario(t, piEnv(shimDir, "badjson"))
}

func TestGoPiStopEmptyOutputIsUnavailable(t *testing.T) {
	// #72 / #47 new contract: empty stdout + exit 0 is unavailable, never pass.
	repo := piRepo(t, filepath.Join(t.TempDir(), "repo"), "")
	runCandidate(t, repo, 0, "run")
	before := readState(t, repo)
	writeFile(t, filepath.Join(repo, "dirty.py"), "X = 1\n")

	res := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), piEnv(shimDir, "empty"), piOptions{})
	requirePiVerdict(t, res, "unavailable")
	if len(res.calls) != 1 || len(dfsStopEntries(res.events)) != 0 {
		t.Fatalf("empty fault must not retry: calls=%d", len(res.calls))
	}
	assertPiSettled(t, res.events)
	after := readState(t, repo)
	if after["tree_hash"] != before["tree_hash"] || after["fail_count"] != float64(0) {
		t.Fatalf("empty unavailable must leave stale receipt untouched, got %v (before %v)", after, before)
	}
	if treeNow := worktreeTreeHash(t, repo); after["tree_hash"] == treeNow {
		t.Fatalf("expected receipt to remain stale for dirty tree %s, matched %s", treeNow, after["tree_hash"])
	}
}

func TestGoPiStopProtocolFaultsAreUnavailable(t *testing.T) {
	modes := []string{
		"whitespace", "truncated", "schema2", "missing-tree",
		"conflict-retry", "unknown-field", "pass-stderr", "pass-exit1",
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			repo := piRepo(t, filepath.Join(t.TempDir(), "repo"), "")
			runCandidate(t, repo, 0, "run")
			writeFile(t, filepath.Join(repo, "dirty.py"), "X = 1\n")
			before := readState(t, repo)

			logPath := filepath.Join(t.TempDir(), "guard-calls.log")
			env := mergeEnv(piEnv(shimDir, mode), map[string]string{"DFS_FAULT_LOG": logPath})
			res := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), env, piOptions{})
			requirePiVerdict(t, res, "unavailable")
			requireSingleGuardCall(t, logPath)
			if len(res.calls) != 1 || len(dfsStopEntries(res.events)) != 0 {
				t.Fatalf("%s fault retried: calls=%d entries=%d", mode, len(res.calls), len(dfsStopEntries(res.events)))
			}
			assertPiSettled(t, res.events)
			if after := readState(t, repo); !reflect.DeepEqual(after, before) {
				t.Fatalf("%s fault modified receipt: before=%v after=%v", mode, before, after)
			}
		})
	}
}

func TestGoPiStopUpgradeCompatibilityMatrix(t *testing.T) {
	t.Run("new-extension-with-old-cli-is-unavailable-once", func(t *testing.T) {
		repo := piRepo(t, filepath.Join(t.TempDir(), "new-ext-old-cli"), "")
		runCandidate(t, repo, 0, "run")
		writeFile(t, filepath.Join(repo, "dirty.py"), "X = 1\n")
		before := readState(t, repo)

		logPath := filepath.Join(t.TempDir(), "legacy-cli.log")
		env := mergeEnv(piEnv(shimDir, "legacy"), map[string]string{"DFS_FAULT_LOG": logPath})
		res := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), env, piOptions{})
		requirePiVerdict(t, res, "unavailable", "install --agent pi")
		requireSingleGuardCall(t, logPath)
		if len(res.calls) != 1 || len(dfsStopEntries(res.events)) != 0 {
			t.Fatalf("old CLI must not trigger retry: calls=%d", len(res.calls))
		}
		assertPiSettled(t, res.events)
		if after := readState(t, repo); !reflect.DeepEqual(after, before) {
			t.Fatalf("old CLI unavailable changed state: %v vs %v", after, before)
		}
	})

	t.Run("old-ext-real-new-cli-then-unprotected-empty-then-refresh", func(t *testing.T) {
		repo := piRepo(t, filepath.Join(t.TempDir(), "old-ext-new-cli"), "")
		legacyBody, err := os.ReadFile(filepath.Join(moduleRoot, "tests", "pi", "testdata", "legacy-pi-stop-v4.5.0.ts"))
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(repo, ".pi", "extensions", "dfs-cli.ts")
		if err := os.WriteFile(target, legacyBody, 0o644); err != nil {
			t.Fatal(err)
		}
		runCandidate(t, repo, 0, "run")
		before := readState(t, repo)

		// Old extension + real new CLI on clean tree: legacy --claude-hook empty stdout pass stays byte-identical.
		realClean := runPi(t, repo, filepath.Join(t.TempDir(), "profile-real-clean"), piEnv(candidateDir(), ""), piOptions{})
		requirePiVerdict(t, realClean, "pass")
		assertSinglePassLegacy(t, realClean.verdicts)
		if after := readState(t, repo); !reflect.DeepEqual(after, before) {
			t.Fatalf("old ext on clean tree changed receipt: %v vs %v", after, before)
		}

		// Unprotected legacy empty-output blind spot with a stale receipt (old ext + guard emitting nothing).
		writeFile(t, filepath.Join(repo, "dirty.py"), "X = 1\n")
		before = readState(t, repo)
		res := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), piEnv(shimDir, "empty"), piOptions{})
		requirePiVerdict(t, res, "pass")
		assertSinglePassLegacy(t, res.verdicts)
		if after := readState(t, repo); !reflect.DeepEqual(after, before) {
			t.Fatalf("legacy pass modified stale receipt: %v", after)
		}
		t.Log("UNPROTECTED legacy extension: old pi-stop.ts + empty guard stdout still reports pass (#72 known limit)")

		runCandidate(t, repo, 0, "install", "--agent", "pi")
		refreshed, readErr := os.ReadFile(target)
		if readErr != nil || !strings.Contains(string(refreshed), "--pi-hook") || strings.Contains(string(refreshed), "--claude-hook") {
			t.Fatalf("install --agent pi did not refresh managed legacy template: err=%v", readErr)
		}
		if err := os.Remove(filepath.Join(repo, "dirty.py")); err != nil {
			t.Fatal(err)
		}
		cleanRun := runPi(t, repo, filepath.Join(t.TempDir(), "profile-refreshed"), piEnv(candidateDir(), ""), piOptions{})
		requirePiVerdict(t, cleanRun, "clean")
		assertCleanVerdict(t, cleanRun.verdicts)
	})
}

func assertSinglePassLegacy(t *testing.T, verdicts []map[string]any) {
	t.Helper()
	if want := []map[string]any{{"status": "pass"}}; !reflect.DeepEqual(verdicts, want) {
		t.Fatalf("legacy verdicts = %v, want %v", verdicts, want)
	}
}
