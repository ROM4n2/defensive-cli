package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func preparePytestStubRepo(t *testing.T, stub, extraConfig string) (string, string) {
	t.Helper()
	repo := initTestRepo(t)
	name := "pytest"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	stubPath := filepath.Join(t.TempDir(), name)
	body, err := os.ReadFile(stub)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stubPath, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pytest.ini"), []byte("[pytest]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"test_a.py", "test_b.py"} {
		path := filepath.Join(repo, "tests", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("def test_ok():\n    assert True\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "app.py"), []byte("VALUE = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	config := "[tests]\ncommand = " + tomlArray(stubPath, "-q") + "\n" + extraConfig + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	add := exec.Command("git", "-C", repo, "add", "-A")
	if combined, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, combined)
	}
	commit := exec.Command(
		"git", "-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"commit", "-q", "-m", "chore: seed resume fixture",
	)
	if combined, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, combined)
	}
	return repo, stubPath
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read counter: %v", err)
	}
	return len(strings.Fields(string(body)))
}

func hasEvent(events []ProgressEvent, kind ProgressKind, shard string) bool {
	for _, event := range events {
		if event.Kind == kind && (shard == "" || event.ShardID == shard) {
			return true
		}
	}
	return false
}

func hasSkippedShard(events []ProgressEvent, shard string) bool {
	for _, event := range events {
		if event.Kind != ProgressResumeSkipped {
			continue
		}
		for _, id := range event.ShardIDs {
			if id == shard {
				return true
			}
		}
	}
	return false
}

func runResumeEvents(t *testing.T, repo string) (Result, []ProgressEvent) {
	t.Helper()
	var events []ProgressEvent
	result := Run(Options{ExplicitCwd: repo, OnProgress: func(event ProgressEvent) { events = append(events, event) }})
	return result, events
}

func writeProgress(t *testing.T, repo string, record storage.ProgressRecord) string {
	t.Helper()
	path := filepath.Join(repo, ".git", "dfs-run-progress.json")
	if err := storage.SaveProgress(path, record); err != nil {
		t.Fatalf("save progress: %v", err)
	}
	return path
}

func lockProgressDir(t *testing.T, repo, progressPath string) func() {
	t.Helper()
	if runtime.GOOS == "windows" {
		handle, err := os.Open(progressPath)
		if err != nil {
			t.Fatal(err)
		}
		return func() { _ = handle.Close() }
	}
	gitDir := filepath.Join(repo, ".git")
	if err := os.Chmod(gitDir, 0o555); err != nil {
		t.Fatal(err)
	}
	return func() { _ = os.Chmod(gitDir, 0o755) }
}

func TestRunResumeSkippedOnlyBlocksBothRunsWithoutProgress(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "1 skipped in 0.01s\n")
	progressPath := filepath.Join(repo, ".git", "dfs-run-progress.json")

	for attempt := 1; attempt <= 2; attempt++ {
		var events []ProgressEvent
		result := Run(Options{ExplicitCwd: repo, OnProgress: func(event ProgressEvent) { events = append(events, event) }})
		if result.Kind != KindBlocked || result.ExitCode != 1 ||
			result.Reason != "run: zero test cases executed — every collected test was skipped/deselected." {
			t.Fatalf("attempt %d result = %+v", attempt, result)
		}
		if hasEvent(events, ProgressShardPassed, "") || hasEvent(events, ProgressResumeSkipped, "") {
			t.Fatalf("attempt %d must not report passed/resumed shards: %+v", attempt, events)
		}
		if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
			t.Fatalf("attempt %d must not leave progress: %v", attempt, err)
		}
		assertNoReceipt(t, repo)
		if got := countLines(t, counter); got != attempt*3 {
			t.Fatalf("attempt %d starts = %d, want %d", attempt, got, attempt*3)
		}
	}
}

func TestRunResumeEmptyOutputWithoutEvidenceBlocks(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "")
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindBlocked || result.ExitCode != 1 ||
		result.Reason != "run: zero test cases executed — no positive test evidence." {
		t.Fatalf("empty output result = %+v", result)
	}
	if hasEvent(events, ProgressShardPassed, "") || hasEvent(events, ProgressResumeSkipped, "") {
		t.Fatalf("empty output events = %+v", events)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-run-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("empty output must not persist progress: %v", err)
	}
	assertNoReceipt(t, repo)
}

func TestRunResumeTrustedFullProgressSkipsAllShards(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "1 skipped in 0.01s\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	tree, _ := git.WorktreeTreeHash(repo)
	progressPath := writeProgress(t, repo, storage.ProgressRecord{
		SchemaVersion: "1", TreeHash: tree, Command: []string{stubPath, "-q"},
		Completed: []string{"tests/test_a.py", "tests/test_b.py"},
		Evidence:  map[string]int{"tests/test_a.py": 2, "tests/test_b.py": 1},
	})
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("trusted progress run = %+v", result)
	}
	if !hasEvent(events, ProgressResumeSkipped, "") || hasEvent(events, ProgressShardPassed, "") {
		t.Fatalf("trusted progress events = %+v", events)
	}
	if got := countLines(t, counter); got != 1 {
		t.Fatalf("starts = %d, want collection only", got)
	}
	if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
		t.Fatalf("progress must clear after verified run: %v", err)
	}
}

func TestRunResumeMixedSuiteSignsWithPositiveEvidence(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT_MATCH", "tests/test_a.py")
	t.Setenv("DFS_ENGINE_STUB_MATCH_OUTPUT", "1 passed in 0.01s\n")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "1 skipped in 0.01s\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("mixed suite run = %+v", result)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("mixed suite events = %+v", events)
	}
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
}

func TestRunResumeTrustedShardWithSkippedPendingShardSigns(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "1 skipped in 0.01s\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	tree, _ := git.WorktreeTreeHash(repo)
	writeProgress(t, repo, storage.ProgressRecord{
		SchemaVersion: "1", TreeHash: tree, Command: []string{stubPath, "-q"},
		Completed: []string{"tests/test_a.py"}, Evidence: map[string]int{"tests/test_a.py": 1},
	})
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("trusted+skipped run = %+v", result)
	}
	if !hasSkippedShard(events, "tests/test_a.py") || hasEvent(events, ProgressShardPassed, "") {
		t.Fatalf("trusted+skipped events = %+v", events)
	}
	if got := countLines(t, counter); got != 2 {
		t.Fatalf("starts = %d, want collect+b", got)
	}
}

func TestRunResumeLegacyPassingProgressRechecksOnce(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	tree, _ := git.WorktreeTreeHash(repo)
	progressPath := writeProgress(t, repo, storage.ProgressRecord{
		SchemaVersion: "1", TreeHash: tree, Command: []string{stubPath, "-q"},
		Completed: []string{"tests/test_a.py", "tests/test_b.py"},
	})
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("legacy passing run = %+v", result)
	}
	if hasEvent(events, ProgressResumeSkipped, "") ||
		!hasEvent(events, ProgressShardPassed, "tests/test_a.py") ||
		!hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("legacy passing events = %+v", events)
	}
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
	if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
		t.Fatalf("legacy progress must clear after verified recheck: %v", err)
	}
}

func TestRunResumeTrustedAndLegacyShardsSplitPerShard(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	tree, _ := git.WorktreeTreeHash(repo)
	writeProgress(t, repo, storage.ProgressRecord{
		SchemaVersion: "1", TreeHash: tree, Command: []string{stubPath, "-q"},
		Completed: []string{"tests/test_a.py", "tests/test_b.py"},
		Evidence:  map[string]int{"tests/test_a.py": 1},
	})
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("mixed evidence run = %+v", result)
	}
	if !hasSkippedShard(events, "tests/test_a.py") ||
		!hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("mixed evidence events = %+v", events)
	}
	if got := countLines(t, counter); got != 2 {
		t.Fatalf("starts = %d, want collect+b", got)
	}
}

func TestRunResumeLegacySkippedProgressBlocksAndConsumes(t *testing.T) {
	stub := buildEngineStub(t)
	for _, tc := range []struct {
		name      string
		completed []string
	}{
		{"full", []string{"tests/test_a.py", "tests/test_b.py"}},
		{"partial", []string{"tests/test_a.py"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
			t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
			t.Setenv("DFS_ENGINE_STUB_OUTPUT", "1 skipped in 0.01s\n")
			counter := filepath.Join(t.TempDir(), "counter.txt")
			t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
			tree, _ := git.WorktreeTreeHash(repo)
			progressPath := writeProgress(t, repo, storage.ProgressRecord{
				SchemaVersion: "1", TreeHash: tree, Command: []string{stubPath, "-q"}, Completed: tc.completed,
			})
			for attempt := 1; attempt <= 2; attempt++ {
				result, events := runResumeEvents(t, repo)
				if result.Kind != KindBlocked || result.ExitCode != 1 ||
					result.Reason != "run: zero test cases executed — every collected test was skipped/deselected." {
					t.Fatalf("attempt %d result = %+v", attempt, result)
				}
				if hasEvent(events, ProgressShardPassed, "") || hasEvent(events, ProgressResumeSkipped, "") {
					t.Fatalf("attempt %d events = %+v", attempt, events)
				}
				if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
					t.Fatalf("attempt %d progress must be consumed: %v", attempt, err)
				}
				assertNoReceipt(t, repo)
				if got := countLines(t, counter); got != attempt*3 {
					t.Fatalf("attempt %d starts = %d want %d", attempt, got, attempt*3)
				}
			}
		})
	}
}

func TestRunResumeInterruptionDoesNotPersistZeroEvidenceShard(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 60")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT_MATCH", "tests/test_a.py")
	t.Setenv("DFS_ENGINE_STUB_MATCH_OUTPUT", "1 skipped in 0.01s\n")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "1 skipped in 0.01s\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_b.py")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	md := newManualDeadline()
	defer md.Expire()
	fallback := time.AfterFunc(5*time.Second, md.Expire)
	defer fallback.Stop()
	md.expireWhen(4*time.Second, func() bool {
		body, err := os.ReadFile(counter)
		return err == nil && len(strings.Fields(string(body))) >= 3
	})
	result, events := runResumeEventsWithContext(t, repo, md)
	if result.Kind != KindBlocked || result.Reason != "run: soft timeout after 60s — 0/2 shard(s) completed." {
		t.Fatalf("interrupted run = %+v", result)
	}
	if hasEvent(events, ProgressShardPassed, "") {
		t.Fatalf("interrupted run must not report passed shards: %+v", events)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-run-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("zero-evidence shard must not be persisted: %v", err)
	}
	assertNoReceipt(t, repo)
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
}

func TestRunResumeReceiptWriteFailureKeepsTrustedProgress(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	statePath := filepath.Join(repo, ".git", "dfs-state.json")
	if err := os.Mkdir(statePath, 0o755); err != nil {
		t.Fatal(err)
	}
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindBlocked || !strings.HasPrefix(result.Reason, "run: could not save the receipt — ") {
		t.Fatalf("receipt failure result = %+v", result)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("receipt failure events = %+v", events)
	}
	progress, ok := storage.LoadProgress(filepath.Join(repo, ".git", "dfs-run-progress.json"))
	if !ok || !reflect.DeepEqual(progress.Evidence, map[string]int{"tests/test_a.py": 1, "tests/test_b.py": 1}) {
		t.Fatalf("receipt failure progress = %+v ok=%v", progress, ok)
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	result, events = runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("retry after receipt failure = %+v", result)
	}
	if !hasEvent(events, ProgressResumeSkipped, "") || hasEvent(events, ProgressShardPassed, "") {
		t.Fatalf("retry after receipt failure events = %+v", events)
	}
	if got := countLines(t, counter); got != 4 {
		t.Fatalf("starts = %d, want first collect+a+b + retry collect", got)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-run-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("progress must clear after retry success: %v", err)
	}
}

func TestRunResumeLegacyConsumeFailureBlocksBeforeRunning(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "1 skipped in 0.01s\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	tree, _ := git.WorktreeTreeHash(repo)
	progressPath := writeProgress(t, repo, storage.ProgressRecord{
		SchemaVersion: "1", TreeHash: tree, Command: []string{stubPath, "-q"},
		Completed: []string{"tests/test_a.py"},
	})
	unlock := lockProgressDir(t, repo, progressPath)
	defer unlock()
	result, events := runResumeEvents(t, repo)
	// On Unix the entire Git directory is read-only: the new receipt
	// transaction must fail before even discovery. Windows locks only the
	// progress file, so the original legacy-consume boundary is exercised.
	wantStarts := 1
	if runtime.GOOS != "windows" {
		wantStarts = 0
		if result.Kind != KindBlocked || !strings.HasPrefix(result.Reason, "run: receipt transaction unavailable — ") {
			t.Fatalf("read-only Git directory must block before execution: %+v", result)
		}
	} else if result.Kind != KindBlocked || !strings.HasPrefix(result.Reason, "run: could not rewrite legacy resume progress — ") ||
		result.Action != "check permissions on the Git directory, then re-run `dfs-cli run`." {
		t.Fatalf("consume failure result = %+v", result)
	}
	if hasEvent(events, ProgressShardPassed, "") {
		t.Fatalf("consume failure must not run shards: %+v", events)
	}
	if wantStarts == 0 {
		if _, err := os.Stat(counter); !os.IsNotExist(err) {
			t.Fatalf("engine started before receipt transaction: %v", err)
		}
	} else if got := countLines(t, counter); got != wantStarts {
		t.Fatalf("starts = %d, want %d", got, wantStarts)
	}
	assertNoReceipt(t, repo)
	unlock()
	if _, err := os.Stat(progressPath); err != nil {
		t.Fatalf("legacy progress should remain after failed consume: %v", err)
	}
	result, events = runResumeEvents(t, repo)
	if result.Kind != KindBlocked || result.Reason != "run: zero test cases executed — every collected test was skipped/deselected." {
		t.Fatalf("retry after unlock = %+v", result)
	}
	if hasEvent(events, ProgressShardPassed, "") {
		t.Fatalf("retry events = %+v", events)
	}
	if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
		t.Fatalf("legacy progress must be consumed after unlock: %v", err)
	}
	assertNoReceipt(t, repo)
	if got := countLines(t, counter); got != wantStarts+3 {
		t.Fatalf("starts = %d, want %d (retry collect/a/b)", got, wantStarts+3)
	}
}

func TestRunResumeRestoredTreeStillReusesTrustedProgress(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	tree, _ := git.WorktreeTreeHash(repo)
	writeProgress(t, repo, storage.ProgressRecord{
		SchemaVersion: "1", TreeHash: tree, Command: []string{stubPath, "-q"},
		Completed: []string{"tests/test_a.py"}, Evidence: map[string]int{"tests/test_a.py": 1},
	})
	if err := os.WriteFile(filepath.Join(repo, "app.py"), []byte("VALUE = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "app.py"), []byte("VALUE = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("restored tree run = %+v", result)
	}
	if !hasSkippedShard(events, "tests/test_a.py") ||
		!hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("restored tree events = %+v", events)
	}
	if got := countLines(t, counter); got != 2 {
		t.Fatalf("starts = %d, want collect+b", got)
	}
}

func TestRunResumeTreeChangeThenRestoreInvalidatesChangedProgress(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	original, _ := git.WorktreeTreeHash(repo)
	writeProgress(t, repo, storage.ProgressRecord{
		SchemaVersion: "1", TreeHash: original, Command: []string{stubPath, "-q"},
		Completed: []string{"tests/test_a.py"}, Evidence: map[string]int{"tests/test_a.py": 1},
	})
	if err := os.WriteFile(filepath.Join(repo, "app.py"), []byte("VALUE = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DFS_ENGINE_STUB_EXIT", "1")
	t.Setenv("DFS_ENGINE_STUB_EXIT_MATCH", "tests/test_b.py")
	result, _ := runResumeEvents(t, repo)
	if result.Kind != KindBlocked || !strings.Contains(result.Reason, "test shard(s) failed") {
		t.Fatalf("changed tree partial run = %+v", result)
	}
	progress, ok := storage.LoadProgress(filepath.Join(repo, ".git", "dfs-run-progress.json"))
	changedTree, _ := git.WorktreeTreeHash(repo)
	if !ok || progress.TreeHash != changedTree || progress.TreeHash == original ||
		!reflect.DeepEqual(progress.Evidence, map[string]int{"tests/test_a.py": 1}) {
		t.Fatalf("changed tree progress = %+v ok=%v", progress, ok)
	}
	if err := os.WriteFile(filepath.Join(repo, "app.py"), []byte("VALUE = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DFS_ENGINE_STUB_EXIT", "")
	before := countLines(t, counter)
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("restored tree run = %+v", result)
	}
	if hasEvent(events, ProgressResumeSkipped, "") {
		t.Fatalf("changed-tree progress must not resume after restore: %+v", events)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") ||
		!hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("restored tree must rerun both shards: %+v", events)
	}
	if got := countLines(t, counter); got != before+3 {
		t.Fatalf("starts = %d want %d", got, before+3)
	}
}

func TestRunResumePytestShardsTimeoutProgressAndRetry(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 60")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n2 tests collected\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_b.py")

	md := newManualDeadline()
	defer md.Expire()
	fallback := time.AfterFunc(5*time.Second, md.Expire)
	defer fallback.Stop()
	md.expireWhen(4*time.Second, func() bool {
		body, err := os.ReadFile(counter)
		return err == nil && len(strings.Fields(string(body))) >= 3
	})
	var events []ProgressEvent
	onProgress := func(event ProgressEvent) { events = append(events, event) }
	started := time.Now()
	result := Run(Options{ExplicitCwd: repo, Context: md, OnProgress: onProgress})
	if elapsed := time.Since(started); elapsed > 6*time.Second {
		t.Fatalf("resume timeout took too long: %s", elapsed)
	}
	if result.Kind != KindBlocked || result.ExitCode != 1 {
		t.Fatalf("timeout result = %+v, want blocked", result)
	}
	if result.Reason != "run: soft timeout after 60s — 1/2 shard(s) completed." {
		t.Fatalf("reason = %q", result.Reason)
	}
	if !strings.Contains(result.Action, "resume the 1 remaining shard(s)") {
		t.Fatalf("action = %q", result.Action)
	}
	for _, header := range []string{"== pytest shard tests/test_a.py ==", "== pytest shard tests/test_b.py =="} {
		if !strings.Contains(result.Tail, header) {
			t.Fatalf("timeout tail missing %q: %q", header, result.Tail)
		}
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") ||
		!hasEvent(events, ProgressShardsCompleted, "") || !hasEvent(events, ProgressShardsPending, "") {
		t.Fatalf("missing timeout progress events: %+v", events)
	}
	progressPath := filepath.Join(repo, ".git", "dfs-run-progress.json")
	progress, ok := storage.LoadProgress(progressPath)
	if !ok || len(progress.Completed) != 1 || progress.Completed[0] != "tests/test_a.py" {
		t.Fatalf("progress = %+v ok=%v", progress, ok)
	}
	if progress.SchemaVersion != "1" || progress.TreeHash == "" ||
		len(progress.Command) != 2 || progress.Command[0] != stubPath || progress.Command[1] != "-q" {
		t.Fatalf("progress scope = %+v", progress)
	}
	if !reflect.DeepEqual(progress.Evidence, map[string]int{"tests/test_a.py": 1}) {
		t.Fatalf("progress evidence after failure = %v", progress.Evidence)
	}
	if !reflect.DeepEqual(progress.Evidence, map[string]int{"tests/test_a.py": 1}) {
		t.Fatalf("progress evidence = %v", progress.Evidence)
	}
	assertNoReceipt(t, repo)
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("first run starts = %d, want collect+a+b = 3", got)
	}

	t.Setenv("DFS_ENGINE_STUB_SLEEP", "")
	events = nil
	result = Run(Options{ExplicitCwd: repo, OnProgress: onProgress})
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("resume retry = %+v, want verified", result)
	}
	if !hasEvent(events, ProgressResumeSkipped, "") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("resume events = %+v", events)
	}
	if got := countLines(t, counter); got != 5 {
		t.Fatalf("total starts = %d, want first 3 + collect+b = 5", got)
	}
	if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
		t.Fatalf("progress must be cleared after verified resume: %v", err)
	}
	state := storage.Load(filepath.Join(repo, ".git", "dfs-state.json"))
	tree, _ := git.WorktreeTreeHash(repo)
	if state.TreeHash != tree || state.Target != "all" {
		t.Fatalf("receipt = %+v, tree=%s", state, tree)
	}
}

func TestRunResumeProgressIsolatedPerWorktree(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 60")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_b.py")
	md := newManualDeadline()
	defer md.Expire()
	fallback := time.AfterFunc(5*time.Second, md.Expire)
	defer fallback.Stop()
	md.expireWhen(4*time.Second, func() bool {
		body, err := os.ReadFile(counter)
		return err == nil && len(strings.Fields(string(body))) >= 3
	})
	result := Run(Options{ExplicitCwd: repo, Context: md})
	if result.Kind != KindBlocked || result.Reason != "run: soft timeout after 60s — 1/2 shard(s) completed." {
		t.Fatalf("timeout result = %+v", result)
	}
	mainProgress := filepath.Join(repo, ".git", "dfs-run-progress.json")
	if _, err := os.Stat(mainProgress); err != nil {
		t.Fatalf("main progress missing: %v", err)
	}
	worktree := filepath.Join(t.TempDir(), "other-worktree")
	add := exec.Command("git", "-C", repo, "worktree", "add", "-b", "other", worktree)
	if combined, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, combined)
	}
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "")
	var events []ProgressEvent
	result = Run(Options{ExplicitCwd: worktree, OnProgress: func(event ProgressEvent) { events = append(events, event) }})
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("worktree run = %+v", result)
	}
	if hasEvent(events, ProgressResumeSkipped, "") {
		t.Fatalf("worktree must not read main progress: %+v", events)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("worktree must run all shards: %+v", events)
	}
	if _, err := os.Stat(mainProgress); err != nil {
		t.Fatalf("worktree run must preserve main progress: %v", err)
	}
	events = nil
	result = Run(Options{ExplicitCwd: repo, OnProgress: func(event ProgressEvent) { events = append(events, event) }})
	if result.Kind != KindVerified || !hasEvent(events, ProgressResumeSkipped, "") {
		t.Fatalf("main resume after worktree run = %+v events=%+v", result, events)
	}
	if _, err := os.Stat(mainProgress); !os.IsNotExist(err) {
		t.Fatalf("main progress must clear after resume: %v", err)
	}
	_ = stubPath
}

func TestRunHeartbeatReportsProgressAndLastOutput(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "300ms")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "first line\n1 passed\n")
	previous := progressInterval
	progressInterval = 50 * time.Millisecond
	defer func() { progressInterval = previous }()
	heartbeats := []ProgressEvent{}
	result := Run(Options{ExplicitCwd: repo, OnProgress: func(event ProgressEvent) {
		if event.Kind == ProgressHeartbeat {
			heartbeats = append(heartbeats, event)
		}
	}})
	if result.Kind != KindVerified {
		t.Fatalf("heartbeat run = %+v", result)
	}
	if len(heartbeats) == 0 {
		t.Fatal("expected at least one heartbeat")
	}
	last := heartbeats[len(heartbeats)-1]
	if len(last.Argv) == 0 || last.Argv[0] != stubPath {
		t.Fatalf("heartbeat argv = %v", last.Argv)
	}
	if !last.HasOutput || last.LastOutput != "1 passed" || last.Elapsed <= 0 {
		t.Fatalf("heartbeat = %+v", last)
	}
}

func TestRunResumeEmptyCollectionAndDiscoveryFailure(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "")
	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindBlocked || result.Reason != "run: zero test cases executed — pytest collected nothing." ||
		result.Action != "point the target at real tests; an empty run is not a pass." {
		t.Fatalf("empty collection = %+v", result)
	}
	assertNoReceipt(t, repo)

	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "partial discovery\n")
	t.Setenv("DFS_ENGINE_STUB_EXIT", "2")
	t.Setenv("DFS_ENGINE_STUB_EXIT_MATCH", "--collect-only")
	result = Run(Options{ExplicitCwd: repo})
	if result.Kind != KindBlocked || !strings.Contains(result.Reason, "exited 2 during test discovery.") ||
		result.Action != "fix the discovery error above, then re-run `dfs-cli run`." {
		t.Fatalf("discovery failure = %+v", result)
	}
	if result.Tail != "partial discovery\n" {
		t.Fatalf("discovery tail = %q", result.Tail)
	}
	assertNoReceipt(t, repo)
}

func TestRunResumeFailureKeepsProgressAndTreeChangeInvalidates(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_EXIT", "1")
	t.Setenv("DFS_ENGINE_STUB_EXIT_MATCH", "tests/test_b.py")
	progressPath := filepath.Join(repo, ".git", "dfs-run-progress.json")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindBlocked || result.Reason != "run: test shard(s) failed: tests/test_b.py (exit 1)." {
		t.Fatalf("failure result = %+v", result)
	}
	progress, ok := storage.LoadProgress(progressPath)
	if !ok || len(progress.Completed) != 1 || progress.Completed[0] != "tests/test_a.py" {
		t.Fatalf("progress after failure = %+v ok=%v", progress, ok)
	}
	assertNoReceipt(t, repo)

	t.Setenv("DFS_ENGINE_STUB_EXIT", "")
	var events []ProgressEvent
	result = Run(Options{ExplicitCwd: repo, OnProgress: func(event ProgressEvent) { events = append(events, event) }})
	if result.Kind != KindVerified || result.ExitCode != 0 || !hasEvent(events, ProgressResumeSkipped, "") {
		t.Fatalf("failure retry = %+v events=%+v", result, events)
	}
	if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
		t.Fatalf("progress must be cleared after retry success: %v", err)
	}

	t.Setenv("DFS_ENGINE_STUB_EXIT", "1")
	_ = Run(Options{ExplicitCwd: repo})
	if err := os.WriteFile(filepath.Join(repo, "app.py"), []byte("VALUE = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DFS_ENGINE_STUB_EXIT", "")
	events = nil
	result = Run(Options{ExplicitCwd: repo, OnProgress: func(event ProgressEvent) { events = append(events, event) }})
	if result.Kind != KindVerified {
		t.Fatalf("tree changed run = %+v", result)
	}
	if hasEvent(events, ProgressResumeSkipped, "") {
		t.Fatalf("stale progress must not resume after tree change: %+v", events)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("tree change must run all shards: %+v", events)
	}
}
