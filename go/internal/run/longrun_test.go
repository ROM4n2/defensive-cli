package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/storage"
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

func TestRunResumePytestShardsTimeoutProgressAndRetry(t *testing.T) {
	stub := buildEngineStub(t)
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 1")
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n2 tests collected\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_b.py")

	var events []ProgressEvent
	onProgress := func(event ProgressEvent) { events = append(events, event) }
	started := time.Now()
	result := Run(Options{ExplicitCwd: repo, OnProgress: onProgress})
	if elapsed := time.Since(started); elapsed > 6*time.Second {
		t.Fatalf("resume timeout took too long: %s", elapsed)
	}
	if result.Kind != KindBlocked || result.ExitCode != 1 {
		t.Fatalf("timeout result = %+v, want blocked", result)
	}
	if result.Reason != "run: soft timeout after 1s — 1/2 shard(s) completed." {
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
	repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 1")
	t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "10s")
	t.Setenv("DFS_ENGINE_STUB_SLEEP_MATCH", "tests/test_b.py")
	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindBlocked || result.Reason != "run: soft timeout after 1s — 1/2 shard(s) completed." {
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
