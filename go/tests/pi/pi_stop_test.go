//go:build pi_e2e

package pi

import (
	"path/filepath"
	"reflect"
	"testing"
)

func candidateDir() string {
	return filepath.Dir(candidateBin)
}

func TestGoPiStopValidReceiptPasses(t *testing.T) {
	repo := piRepo(t, filepath.Join(t.TempDir(), "valid"), "")
	runCandidate(t, repo, 0, "run")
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
	assertSinglePass(t, rec.verdicts)
	assertPiSettled(t, rec.events)
	if after := readState(t, repo); !reflect.DeepEqual(after, before) {
		t.Fatalf("recovery pass modified receipt: before=%v after=%v", before, after)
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

func TestGoPiStopEmptyOutputIsLegalPassContract(t *testing.T) {
	// #47 documented boundary: empty stdout + exit 0 is the frozen legal pass contract.
	// Pi reports pass even though the old receipt is stale and no new receipt is signed.
	repo := piRepo(t, filepath.Join(t.TempDir(), "repo"), "")
	runCandidate(t, repo, 0, "run")
	before := readState(t, repo)
	writeFile(t, filepath.Join(repo, "dirty.py"), "X = 1\n")

	res := runPi(t, repo, filepath.Join(t.TempDir(), "profile"), piEnv(shimDir, "empty"), piOptions{})
	if res.code != 0 || len(res.calls) != 1 {
		t.Fatalf("empty fault Pi code=%d calls=%d, want 0/1", res.code, len(res.calls))
	}
	assertSinglePass(t, res.verdicts)
	assertPiSettled(t, res.events)
	after := readState(t, repo)
	if after["tree_hash"] != before["tree_hash"] || after["fail_count"] != float64(0) {
		t.Fatalf("empty pass must leave stale receipt untouched, got %v (before %v)", after, before)
	}
	if treeNow := worktreeTreeHash(t, repo); after["tree_hash"] == treeNow {
		t.Fatalf("expected receipt to remain stale for dirty tree %s, matched %s", treeNow, after["tree_hash"])
	}
}
