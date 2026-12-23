package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/storage"
)

func invocationCounts(t *testing.T, path string, shards []string) map[string]int {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read invocation log: %v", err)
	}
	counts := map[string]int{"collect": 0}
	for _, shard := range shards {
		counts[shard] = 0
	}
	for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatalf("decode invocation log line %q: %v", line, err)
		}
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "--collect-only") {
			counts["collect"]++
			continue
		}
		for _, shard := range shards {
			if strings.Contains(joined, shard) {
				counts[shard]++
				break
			}
		}
	}
	return counts
}

func runResumeEventsWithStore(t *testing.T, repo string, store progressStore) (Result, []ProgressEvent) {
	t.Helper()
	var events []ProgressEvent
	result := Run(Options{
		ExplicitCwd: repo, store: store,
		OnProgress: func(event ProgressEvent) { events = append(events, event) },
	})
	return result, events
}

func runResumeEventsWithContext(t *testing.T, repo string, ctx context.Context) (Result, []ProgressEvent) {
	t.Helper()
	var events []ProgressEvent
	result := Run(Options{
		ExplicitCwd: repo, Context: ctx,
		OnProgress: func(event ProgressEvent) { events = append(events, event) },
	})
	return result, events
}

type scriptedProgressStore struct {
	inner     progressStore
	failSave  map[int]bool
	failClear bool
	saveCalls int
}

func newScriptedProgressStore(failSave ...int) *scriptedProgressStore {
	failures := make(map[int]bool, len(failSave))
	for _, call := range failSave {
		failures[call] = true
	}
	return &scriptedProgressStore{inner: diskProgressStore{}, failSave: failures}
}

func (s *scriptedProgressStore) Load(path string) (storage.ProgressRecord, error) {
	return s.inner.Load(path)
}

func (s *scriptedProgressStore) Save(path string, record storage.ProgressRecord) error {
	s.saveCalls++
	if s.failSave[s.saveCalls] {
		return errors.New("injected progress save failure")
	}
	return s.inner.Save(path, record)
}

func (s *scriptedProgressStore) Clear(path string) error {
	if s.failClear {
		return errors.New("injected progress cleanup failure")
	}
	return s.inner.Clear(path)
}

func addCommittedPytestFile(t *testing.T, repo, name string) {
	t.Helper()
	rel := filepath.Join("tests", name)
	path := filepath.Join(repo, rel)
	if err := os.WriteFile(path, []byte("def test_ok():\n    assert True\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	add := exec.Command("git", "-C", repo, "add", rel)
	if combined, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git add %s: %v\n%s", rel, err, combined)
	}
	commit := exec.Command(
		"git", "-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"commit", "-q", "-m", "chore: add resume shard",
	)
	if combined, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit %s: %v\n%s", rel, err, combined)
	}
}

func TestRunResumeCompleteUnwritableProgressBlocksWithoutResumePromise(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 3")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_b.py")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	progressPath := filepath.Join(repo, ".git", "dfs-run-progress.json")
	if err := os.MkdirAll(filepath.Join(progressPath, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindBlocked || result.ExitCode != 1 {
		t.Fatalf("unwritable progress timeout = %+v", result)
	}
	if !strings.Contains(result.Reason, "run: soft timeout after 3s — 1/2 shard(s) completed.") ||
		!strings.Contains(result.Reason, "Resume progress could not be saved") {
		t.Fatalf("reason = %q", result.Reason)
	}
	if strings.Contains(result.Action, "resume the 1 remaining") || !strings.Contains(result.Action, "recheck") {
		t.Fatalf("action must not promise resume of unsaved shards: %q", result.Action)
	}
	if result.Recovery == nil || result.Recovery.SaveError == "" || result.Recovery.LoadError == "" ||
		result.Recovery.SavedKnown || !reflect.DeepEqual(result.Recovery.Executed, []string{"tests/test_a.py"}) {
		t.Fatalf("recovery = %+v", result.Recovery)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") {
		t.Fatalf("unwritable progress events = %+v", events)
	}
	if info, err := os.Stat(progressPath); err != nil || !info.IsDir() {
		t.Fatalf("progress path must remain the unwritable directory: err=%v", err)
	}
	assertNoReceipt(t, repo)
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
	if got := invocationCounts(t, argvLog, []string{"tests/test_a.py", "tests/test_b.py"}); !reflect.DeepEqual(got,
		map[string]int{"collect": 1, "tests/test_a.py": 1, "tests/test_b.py": 1}) {
		t.Fatalf("first run starts = %v", got)
	}
}

func TestRunResumePartialSaveFailureKeepsSavedSnapshot(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 2")
	addCommittedPytestFile(t, repo, "test_c.py")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\ntests/test_c.py::test_c\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_c.py")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	progressPath := filepath.Join(repo, ".git", "dfs-run-progress.json")
	store := newScriptedProgressStore(2)
	result, events := runResumeEventsWithStore(t, repo, store)
	if result.Kind != KindBlocked || result.ExitCode != 1 {
		t.Fatalf("partial save timeout = %+v", result)
	}
	if !strings.Contains(result.Reason, "run: soft timeout after 2s — 2/3 shard(s) completed.") ||
		!strings.Contains(result.Reason, "Resume progress could not be saved — injected progress save failure.") {
		t.Fatalf("reason = %q", result.Reason)
	}
	if !strings.Contains(result.Action, "resume the 1 saved shard(s)") ||
		!strings.Contains(result.Action, "recheck the 2 other shard(s)") ||
		strings.Contains(result.Action, "resume the 1 remaining") {
		t.Fatalf("action = %q", result.Action)
	}
	if result.Recovery == nil || !result.Recovery.SavedKnown ||
		!reflect.DeepEqual(result.Recovery.Executed, []string{"tests/test_a.py", "tests/test_b.py"}) ||
		!reflect.DeepEqual(result.Recovery.Saved, []string{"tests/test_a.py"}) ||
		!reflect.DeepEqual(result.Recovery.Recheck, []string{"tests/test_b.py", "tests/test_c.py"}) ||
		result.Recovery.SaveError == "" {
		t.Fatalf("recovery = %+v", result.Recovery)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("partial save events = %+v", events)
	}
	progress, ok := storage.LoadProgress(progressPath)
	if !ok || !reflect.DeepEqual(progress.Completed, []string{"tests/test_a.py"}) ||
		!reflect.DeepEqual(progress.Evidence, map[string]int{"tests/test_a.py": 1}) {
		t.Fatalf("saved progress after partial failure = %+v ok=%v", progress, ok)
	}
	assertNoReceipt(t, repo)
	if got := countLines(t, counter); got != 4 {
		t.Fatalf("starts = %d, want collect+a+b+c", got)
	}
	shards := []string{"tests/test_a.py", "tests/test_b.py", "tests/test_c.py"}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 1, "tests/test_a.py": 1, "tests/test_b.py": 1, "tests/test_c.py": 1}) {
		t.Fatalf("first run starts = %v", got)
	}

	t.Setenv("DFS_ENGINE_STUB_SLEEP", "")
	result, events = runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("partial save retry = %+v", result)
	}
	if !hasSkippedShard(events, "tests/test_a.py") ||
		hasSkippedShard(events, "tests/test_b.py") ||
		!hasEvent(events, ProgressShardPassed, "tests/test_b.py") ||
		!hasEvent(events, ProgressShardPassed, "tests/test_c.py") {
		t.Fatalf("partial save retry events = %+v", events)
	}
	if got := countLines(t, counter); got != 7 {
		t.Fatalf("total starts = %d, want first 4 + collect+b+c", got)
	}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 2, "tests/test_a.py": 1, "tests/test_b.py": 2, "tests/test_c.py": 2}) {
		t.Fatalf("retry starts = %v", got)
	}
	if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
		t.Fatalf("progress must clear after verified retry: %v", err)
	}
}

func TestRunResumeLaterSaveCoversEarlierGap(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 2")
	addCommittedPytestFile(t, repo, "test_c.py")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\ntests/test_c.py::test_c\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_c.py")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	progressPath := filepath.Join(repo, ".git", "dfs-run-progress.json")
	result, _ := runResumeEventsWithStore(t, repo, newScriptedProgressStore(1))
	if result.Kind != KindBlocked || result.ExitCode != 1 {
		t.Fatalf("recovered save timeout = %+v", result)
	}
	if result.Reason != "run: soft timeout after 2s — 2/3 shard(s) completed." {
		t.Fatalf("reason = %q", result.Reason)
	}
	if !strings.Contains(result.Action, "resume the 1 remaining shard(s)") || result.Recovery != nil {
		t.Fatalf("recovered save action=%q recovery=%+v", result.Action, result.Recovery)
	}
	progress, ok := storage.LoadProgress(progressPath)
	if !ok || !reflect.DeepEqual(progress.Completed, []string{"tests/test_a.py", "tests/test_b.py"}) ||
		!reflect.DeepEqual(progress.Evidence, map[string]int{"tests/test_a.py": 1, "tests/test_b.py": 1}) {
		t.Fatalf("later save must cover earlier gap: %+v ok=%v", progress, ok)
	}
	if got := countLines(t, counter); got != 4 {
		t.Fatalf("starts = %d, want collect+a+b+c", got)
	}
	shards := []string{"tests/test_a.py", "tests/test_b.py", "tests/test_c.py"}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 1, "tests/test_a.py": 1, "tests/test_b.py": 1, "tests/test_c.py": 1}) {
		t.Fatalf("first run starts = %v", got)
	}

	t.Setenv("DFS_ENGINE_STUB_SLEEP", "")
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("recovered save retry = %+v", result)
	}
	if !hasSkippedShard(events, "tests/test_a.py") || !hasSkippedShard(events, "tests/test_b.py") ||
		hasSkippedShard(events, "tests/test_c.py") || !hasEvent(events, ProgressShardPassed, "tests/test_c.py") {
		t.Fatalf("recovered save retry events = %+v", events)
	}
	if got := countLines(t, counter); got != 6 {
		t.Fatalf("total starts = %d, want first 4 + collect+c", got)
	}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 2, "tests/test_a.py": 1, "tests/test_b.py": 1, "tests/test_c.py": 2}) {
		t.Fatalf("retry starts = %v", got)
	}
	if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
		t.Fatalf("progress must clear after verified retry: %v", err)
	}
}

func TestRunResumeUnsavedPassedShardFailureKeepsRootCause(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_EXIT", "1")
	t.Setenv("DFS_ENGINE_STUB_EXIT_MATCH", "tests/test_b.py")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	result, _ := runResumeEventsWithStore(t, repo, newScriptedProgressStore(1))
	if result.Kind != KindBlocked || result.ExitCode != 1 ||
		!strings.HasPrefix(result.Reason, "run: test shard(s) failed: tests/test_b.py (exit 1).") ||
		!strings.Contains(result.Reason, "Resume progress could not be saved — injected progress save failure.") {
		t.Fatalf("unsaved failure result = %+v", result)
	}
	if !strings.Contains(result.Action, "no saved progress is available") ||
		!strings.Contains(result.Action, "must be rechecked") ||
		strings.Contains(result.Action, "resume the 1 remaining") {
		t.Fatalf("action = %q", result.Action)
	}
	if result.Recovery == nil || result.Recovery.SaveError == "" ||
		!reflect.DeepEqual(result.Recovery.Executed, []string{"tests/test_a.py"}) {
		t.Fatalf("recovery = %+v", result.Recovery)
	}
	assertNoReceipt(t, repo)
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
	shards := []string{"tests/test_a.py", "tests/test_b.py"}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 1, "tests/test_a.py": 1, "tests/test_b.py": 1}) {
		t.Fatalf("first run starts = %v", got)
	}

	t.Setenv("DFS_ENGINE_STUB_EXIT", "")
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 || hasEvent(events, ProgressResumeSkipped, "") {
		t.Fatalf("unsaved failure retry = %+v events=%+v", result, events)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("retry must recheck both shards: %+v", events)
	}
	if got := countLines(t, counter); got != 6 {
		t.Fatalf("total starts = %d, want collect+a+b twice", got)
	}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 2, "tests/test_a.py": 2, "tests/test_b.py": 2}) {
		t.Fatalf("retry starts = %v", got)
	}
}

func TestRunResumeUnsavedPassedShardTimeoutDoesNotPromiseResume(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 2")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_b.py")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	result, _ := runResumeEventsWithStore(t, repo, newScriptedProgressStore(1))
	if result.Kind != KindBlocked || result.ExitCode != 1 ||
		!strings.Contains(result.Reason, "run: soft timeout after 2s — 1/2 shard(s) completed.") ||
		!strings.Contains(result.Reason, "Resume progress could not be saved — injected progress save failure.") {
		t.Fatalf("unsaved timeout result = %+v", result)
	}
	if !strings.Contains(result.Action, "no saved progress is available") ||
		!strings.Contains(result.Action, "must be rechecked") ||
		strings.Contains(result.Action, "resume the 1 remaining") {
		t.Fatalf("action = %q", result.Action)
	}
	if result.Recovery == nil || !result.Recovery.SavedKnown || len(result.Recovery.Saved) != 0 ||
		!reflect.DeepEqual(result.Recovery.Executed, []string{"tests/test_a.py"}) ||
		!reflect.DeepEqual(result.Recovery.Recheck, []string{"tests/test_a.py", "tests/test_b.py"}) {
		t.Fatalf("recovery = %+v", result.Recovery)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-run-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("failed save must not leave progress: %v", err)
	}
	assertNoReceipt(t, repo)
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
	shards := []string{"tests/test_a.py", "tests/test_b.py"}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 1, "tests/test_a.py": 1, "tests/test_b.py": 1}) {
		t.Fatalf("first run starts = %v", got)
	}

	t.Setenv("DFS_ENGINE_STUB_SLEEP", "")
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 || hasEvent(events, ProgressResumeSkipped, "") {
		t.Fatalf("unsaved timeout retry = %+v events=%+v", result, events)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("retry must recheck both shards: %+v", events)
	}
	if got := countLines(t, counter); got != 6 {
		t.Fatalf("total starts = %d, want collect+a+b twice", got)
	}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 2, "tests/test_a.py": 2, "tests/test_b.py": 2}) {
		t.Fatalf("retry starts = %v", got)
	}
}

func TestRunResumeSaveFailureAfterAllPassIsVisible(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	result, events := runResumeEventsWithStore(t, repo, newScriptedProgressStore(1, 2))
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("save failure all-pass run = %+v", result)
	}
	if result.Recovery == nil || result.Recovery.SaveError == "" || result.Recovery.CleanupError != "" ||
		!reflect.DeepEqual(result.Recovery.Executed, []string{"tests/test_a.py", "tests/test_b.py"}) {
		t.Fatalf("save failure recovery = %+v", result.Recovery)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("save failure events = %+v", events)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-run-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("failed saves must not leave progress: %v", err)
	}
	state := storage.Load(filepath.Join(repo, ".git", "dfs-state.json"))
	tree, _ := git.WorktreeTreeHash(repo)
	if state.TreeHash != tree || state.Target != "all" {
		t.Fatalf("receipt = %+v tree=%s", state, tree)
	}
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
}

func TestRunResumeCorruptProgressDoesNotPromiseResume(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 1")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_a.py")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	progressPath := filepath.Join(repo, ".git", "dfs-run-progress.json")
	if err := os.WriteFile(progressPath, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, _ := runResumeEvents(t, repo)
	if result.Kind != KindBlocked || result.ExitCode != 1 ||
		!strings.Contains(result.Reason, "run: soft timeout after 1s — 0/2 shard(s) completed.") ||
		!strings.Contains(result.Reason, "Resume progress could not be read — invalid progress JSON") {
		t.Fatalf("corrupt progress timeout = %+v", result)
	}
	if !strings.Contains(result.Action, "saved progress could not be confirmed") ||
		!strings.Contains(result.Action, "rechecked") || strings.Contains(result.Action, "resume the") {
		t.Fatalf("action = %q", result.Action)
	}
	if result.Recovery == nil || result.Recovery.LoadError == "" || result.Recovery.SavedKnown {
		t.Fatalf("recovery = %+v", result.Recovery)
	}
	body, err := os.ReadFile(progressPath)
	if err != nil || string(body) != "{broken" {
		t.Fatalf("corrupt progress must not be rewritten before any pass: %q err=%v", body, err)
	}
	assertNoReceipt(t, repo)
	if got := countLines(t, counter); got != 2 {
		t.Fatalf("starts = %d, want collect+a", got)
	}
	shards := []string{"tests/test_a.py", "tests/test_b.py"}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 1, "tests/test_a.py": 1, "tests/test_b.py": 0}) {
		t.Fatalf("first run starts = %v", got)
	}

	t.Setenv("DFS_ENGINE_STUB_SLEEP", "")
	result, events := runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 || result.Recovery != nil {
		t.Fatalf("corrupt progress retry = %+v recovery=%+v", result, result.Recovery)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("corrupt progress retry events = %+v", events)
	}
	if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
		t.Fatalf("corrupt progress must clear after verified run: %v", err)
	}
	if got := countLines(t, counter); got != 5 {
		t.Fatalf("total starts = %d, want first 2 + collect+a+b", got)
	}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 2, "tests/test_a.py": 2, "tests/test_b.py": 1}) {
		t.Fatalf("retry starts = %v", got)
	}
}

func TestRunResumeCleanupFailureIsVisibleAfterPass(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	store := newScriptedProgressStore()
	store.failClear = true
	result, events := runResumeEventsWithStore(t, repo, store)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("cleanup failure run = %+v", result)
	}
	if result.Recovery == nil || result.Recovery.CleanupError == "" || result.Recovery.SaveError != "" {
		t.Fatalf("cleanup failure recovery = %+v", result.Recovery)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("cleanup failure events = %+v", events)
	}
	progress, ok := storage.LoadProgress(filepath.Join(repo, ".git", "dfs-run-progress.json"))
	if !ok || !reflect.DeepEqual(progress.Completed, []string{"tests/test_a.py", "tests/test_b.py"}) {
		t.Fatalf("cleanup failure must leave real progress: %+v ok=%v", progress, ok)
	}
	state := storage.Load(filepath.Join(repo, ".git", "dfs-state.json"))
	tree, _ := git.WorktreeTreeHash(repo)
	if state.TreeHash != tree || state.Target != "all" {
		t.Fatalf("receipt = %+v tree=%s", state, tree)
	}
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
}

func TestRunResumeSaveFailureThenReceiptFailureBlocks(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	statePath := filepath.Join(repo, ".git", "dfs-state.json")
	if err := os.Mkdir(statePath, 0o755); err != nil {
		t.Fatal(err)
	}
	result, _ := runResumeEventsWithStore(t, repo, newScriptedProgressStore(1, 2))
	if result.Kind != KindBlocked || result.ExitCode != 1 ||
		!strings.HasPrefix(result.Reason, "run: could not save the receipt — ") ||
		!strings.Contains(result.Reason, "Resume progress could not be saved — injected progress save failure.") {
		t.Fatalf("receipt+progress failure = %+v", result)
	}
	if result.Recovery == nil || result.Recovery.SaveError == "" {
		t.Fatalf("recovery = %+v", result.Recovery)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-run-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("failed saves must not leave progress: %v", err)
	}
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	result, _ = runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("retry after receipt failure = %+v", result)
	}
	if got := countLines(t, counter); got != 6 {
		t.Fatalf("total starts = %d, want collect+a+b twice", got)
	}
}

func TestRunResumeCancelKeepsSavedProgress(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_b.py")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fallback := time.AfterFunc(5*time.Second, cancel)
	defer fallback.Stop()
	go func() {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			// The stub records the counter before its argv log. Cancel only after
			// the third complete invocation record, not the earlier start marker.
			if body, err := os.ReadFile(argvLog); err == nil && strings.Count(string(body), "\n") >= 3 {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	result, events := runResumeEventsWithContext(t, repo, ctx)
	if result.Kind != KindBlocked || result.ExitCode != 1 || !strings.Contains(result.Reason, "canceled") {
		t.Fatalf("canceled resume run = %+v", result)
	}
	if result.Recovery != nil {
		t.Fatalf("normal cancel must not report degraded recovery: %+v", result.Recovery)
	}
	if !hasEvent(events, ProgressShardPassed, "tests/test_a.py") {
		t.Fatalf("canceled events = %+v", events)
	}
	progressPath := filepath.Join(repo, ".git", "dfs-run-progress.json")
	progress, ok := storage.LoadProgress(progressPath)
	if !ok || !reflect.DeepEqual(progress.Completed, []string{"tests/test_a.py"}) {
		t.Fatalf("canceled progress = %+v ok=%v", progress, ok)
	}
	assertNoReceipt(t, repo)
	if got := countLines(t, counter); got != 3 {
		t.Fatalf("starts = %d, want collect+a+b", got)
	}
	shards := []string{"tests/test_a.py", "tests/test_b.py"}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 1, "tests/test_a.py": 1, "tests/test_b.py": 1}) {
		t.Fatalf("first run starts = %v", got)
	}

	t.Setenv("DFS_ENGINE_STUB_SLEEP", "")
	result, events = runResumeEvents(t, repo)
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("retry after cancel = %+v", result)
	}
	if !hasSkippedShard(events, "tests/test_a.py") || !hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
		t.Fatalf("retry after cancel events = %+v", events)
	}
	if got := countLines(t, counter); got != 5 {
		t.Fatalf("total starts = %d, want first 3 + collect+b", got)
	}
	if got := invocationCounts(t, argvLog, shards); !reflect.DeepEqual(got,
		map[string]int{"collect": 2, "tests/test_a.py": 1, "tests/test_b.py": 2}) {
		t.Fatalf("retry starts = %v", got)
	}
	if _, err := os.Stat(progressPath); !os.IsNotExist(err) {
		t.Fatalf("progress must clear after verified retry: %v", err)
	}
}

func TestResumeProgressSnapshotDoesNotAliasMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dfs-run-progress.json")
	store := newScriptedProgressStore(2)
	progress, err := openResumeProgress(store, path, true, "tree-1", []string{"pytest", "-q"}, []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	progress.recordPassed("a", 1)
	progress.recordPassed("b", 2)
	if !reflect.DeepEqual(progress.completed, []string{"a", "b"}) || progress.evidence["b"] != 2 {
		t.Fatalf("memory progress = completed %v evidence %v", progress.completed, progress.evidence)
	}
	if !reflect.DeepEqual(progress.saved, []string{"a"}) ||
		!reflect.DeepEqual(progress.savedEvidence, map[string]int{"a": 1}) {
		t.Fatalf("saved snapshot was polluted: ids=%v evidence=%v", progress.saved, progress.savedEvidence)
	}
	progress.verifySaved()
	if !progress.savedKnown || !reflect.DeepEqual(progress.saved, []string{"a"}) ||
		!reflect.DeepEqual(progress.savedEvidence, map[string]int{"a": 1}) ||
		!reflect.DeepEqual(progress.recheckIDs(), []string{"b"}) {
		t.Fatalf("verified snapshot = known=%v ids=%v evidence=%v recheck=%v",
			progress.savedKnown, progress.saved, progress.savedEvidence, progress.recheckIDs())
	}
}
