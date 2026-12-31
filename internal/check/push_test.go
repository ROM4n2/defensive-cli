package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

func pushTestGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func pushTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	pushTestGit(t, repo, "init", "-q", "-b", "main")
	// Git's config command is not under test. Seed these fixed local settings
	// in one append while preserving all platform-specific git init settings.
	f, err := os.OpenFile(filepath.Join(repo, ".git", "config"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteString(`
[user]
	name = Push Test
	email = push@example.invalid
[commit]
	gpgsign = false
[core]
	autocrlf = false
`)
	closeErr := f.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	return repo
}

func pushTestCommit(t *testing.T, repo, rel, content, msg string) string {
	t.Helper()
	full := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	pushTestGit(t, repo, "add", "-A")
	pushTestGit(t, repo, "commit", "-q", "-m", msg)
	return pushTestGit(t, repo, "rev-parse", "HEAD")
}

func TestReadStdinNonblockingOpenPipeReturnsWithoutEOF(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	start := time.Now()
	go func() {
		text, err := readStdinNonblocking(r, 80*time.Millisecond)
		done <- result{text: text, err: err}
	}()
	select {
	case got := <-done:
		if got.text != "" || got.err == nil {
			t.Fatalf("expected incomplete read from idle pipe, got %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readStdinNonblocking hung on open pipe without EOF")
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("stdin wait took too long: %v", elapsed)
	}
}

func TestReadStdinNonblockingReadsPipeDataAndRegularFile(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = w.WriteString("hello stdin\n")
		_ = w.Close()
	}()
	if got, err := readStdinNonblocking(r, time.Second); got != "hello stdin\n" || err != nil {
		t.Fatalf("pipe data mismatch: got %q", got)
	}
	_ = r.Close()

	path := filepath.Join(t.TempDir(), "stdin.txt")
	if err := os.WriteFile(path, []byte("from file\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got, err := readStdinNonblocking(f, 50*time.Millisecond); got != "from file\nline2\n" || err != nil {
		t.Fatalf("regular file stdin mismatch: got %q", got)
	}
}

func TestPrePushLeavesNoCoverageGaps(t *testing.T) {
	if len(config.CoverageGaps) != 0 {
		t.Fatalf("expected CoverageGaps to be empty after pre-push port, got %v", config.CoverageGaps)
	}
}

func TestCommitsFromStdinRefsZeroSHAAndNewBranch(t *testing.T) {
	repo := pushTestRepo(t)
	sha0 := pushTestCommit(t, repo, "a.txt", "base\n", "init")
	pushTestGit(t, repo, "update-ref", "refs/remotes/origin/main", sha0)

	shaA := pushTestCommit(t, repo, "b.txt", "update\n", "commit A")
	pushTestGit(t, repo, "checkout", "-q", "-b", "feat")
	shaB := pushTestCommit(t, repo, "c.txt", "feat\n", "commit B")

	zero := strings.Repeat("0", 40)
	input := strings.Join([]string{
		"refs/heads/main " + strings.Repeat("0", 40) + " refs/heads/main " + sha0, // branch deletion skipped
		"refs/heads/main " + shaA + " refs/heads/main " + sha0,
		"refs/heads/feat " + shaB + " refs/heads/feat " + zero, // new branch -> --not --remotes
		"refs/heads/dup " + shaA + " refs/heads/dup " + sha0,   // duplicate SHA deduped
	}, "\n") + "\n"

	got, err := commitsFromStdin(repo, input, git.RevList)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{shaA, shaB}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("commitsFromStdin = %v, want %v", got, want)
	}
}

func TestPrePushRangeBypassesStdinAndBlocksInvalidRange(t *testing.T) {
	repo := pushTestRepo(t)
	pushTestCommit(t, repo, "a.txt", "clean\n", "init")
	pushTestCommit(t, repo, "b.txt", "clean 2\n", "second")
	rng := "HEAD~1..HEAD"

	// Open pipe with no writer data: a valid --range must bypass stdin entirely.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	done := make(chan Result, 1)
	go func() { done <- prePush(Options{ExplicitCwd: repo, Range: &rng}, r, time.Now) }()
	select {
	case res := <-done:
		if res.ExitCode != 0 {
			t.Fatalf("expected clean pass on HEAD~1..HEAD, got %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pre-push with --range blocked reading stdin")
	}

	badRange := "does-not-exist..HEAD"
	res := prePush(Options{ExplicitCwd: repo, Range: &badRange}, r, time.Now)
	if res.ExitCode != 1 {
		t.Fatalf("invalid range must exit 1, got %d", res.ExitCode)
	}
	wantTexts := []string{
		"leak(push): invalid revision range: " + badRange,
		"pass a range Git can resolve, e.g. `origin/main..HEAD`.",
		"pre-push leak scan failed (see findings above)",
		"clean the commits before pushing.",
	}
	if len(res.Events) != len(wantTexts) {
		t.Fatalf("expected %d events, got %+v", len(wantTexts), res.Events)
	}
	for i, text := range wantTexts {
		if res.Events[i].Text != text {
			t.Fatalf("event %d text = %q, want %q", i, res.Events[i].Text, text)
		}
	}
}

func TestPrePushBudgetExpiryFailsClosedWithoutPartialFindings(t *testing.T) {
	repo := pushTestRepo(t)
	sha0 := pushTestCommit(t, repo, "base.txt", "ok\n", "init")
	secret := "sk-" + strings.Repeat("A", 28)
	pushTestCommit(t, repo, "s1.py", "K = '"+secret+"'\n", "leak 1")
	sha2 := pushTestCommit(t, repo, "s2.py", "K2 = '"+secret+"'\n", "leak 2")
	rng := sha0 + ".." + sha2

	t0 := time.Unix(1000, 0)
	calls := 0
	now := func() time.Time {
		calls++
		if calls == 1 {
			return t0
		}
		return t0.Add(11 * time.Second)
	}

	res := prePush(Options{ExplicitCwd: repo, Range: &rng, BudgetS: 10}, nil, now)
	if res.ExitCode != 1 {
		t.Fatalf("budget expiry must fail closed with exit 1, got %d", res.ExitCode)
	}
	for _, ev := range res.Events {
		if ev.Kind == EventFinding || strings.Contains(ev.Text, secret) {
			t.Fatalf("partial scan findings must not be printed on budget failure: %+v", res.Events)
		}
	}
	if len(res.Events) != 4 ||
		!strings.Contains(res.Events[0].Text, "exceeded 10s scan budget at 0/2 commits; failing closed.") ||
		!strings.Contains(res.Events[1].Text, "raise --budget-s and retry (scanned 0/2 commits).") ||
		res.Events[2].Text != "pre-push leak scan failed (see findings above)" {
		t.Fatalf("unexpected budget failure events: %+v", res.Events)
	}
}

func TestPrePushStdinPipeDetectsLeakAndZeroCommitPass(t *testing.T) {
	repo := pushTestRepo(t)
	sha0 := pushTestCommit(t, repo, "base.txt", "ok\n", "init")
	secret := "sk-" + strings.Repeat("B", 28)
	sha1 := pushTestCommit(t, repo, "creds.py", "KEY = '"+secret+"'\n", "add secret")

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = w.WriteString("refs/heads/main " + sha1 + " refs/heads/main " + sha0 + "\n")
		_ = w.Close()
	}()
	defer r.Close()

	res := prePush(Options{ExplicitCwd: repo}, r, time.Now)
	if res.ExitCode != 1 {
		t.Fatalf("expected leak block, got %+v", res)
	}
	foundLine := false
	lastBlockOK := false
	for _, ev := range res.Events {
		if ev.Kind == EventFinding && strings.HasPrefix(ev.Text, "[LINE] "+sha1[:10]+":creds.py:1: ") {
			foundLine = true
		}
	}
	if len(res.Events) >= 2 {
		lastBlockOK = res.Events[len(res.Events)-2].Kind == EventBlock &&
			res.Events[len(res.Events)-2].Text == "pre-push leak scan failed (see findings above)"
	}
	if !foundLine || !lastBlockOK {
		t.Fatalf("missing expected finding or wrapper block in events: %+v", res.Events)
	}

	// Empty stdin (no rev-range) -> 0 commits pass on stderr, never stdout PASS tag loss.
	emptyR, emptyW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = emptyW.Close()
	defer emptyR.Close()
	zeroRes := prePush(Options{ExplicitCwd: repo}, emptyR, time.Now)
	if zeroRes.ExitCode != 0 || len(zeroRes.Events) != 1 ||
		zeroRes.Events[0].Kind != EventStderrLine ||
		zeroRes.Events[0].Text != "[PASS] leak-check (--push): 0 commits to scan." {
		t.Fatalf("0-commit pass mismatch: %+v", zeroRes)
	}
}
