package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

func realPushReads() pushGitReads {
	return pushGitReads{
		revList: git.RevList, messages: git.CommitMessagesBatch, diff: git.CommitDiffZeroContext,
	}
}

func assertIncompletePushBlocked(t *testing.T, res Result, reason string) {
	t.Helper()
	if res.ExitCode != 1 {
		t.Fatalf("incomplete scan must block, got %+v", res)
	}
	var gotReason bool
	for _, ev := range res.Events {
		if ev.Kind == EventBlock && strings.Contains(ev.Text, reason) {
			gotReason = true
		}
		if strings.Contains(ev.Text, "[PASS]") || ev.Kind == EventFinding ||
			strings.Contains(ev.Text, "sensitive-partial-output") {
			t.Fatalf("incomplete scan must not emit pass or partial findings: %+v", res.Events)
		}
	}
	if !gotReason {
		t.Fatalf("missing failure reason %q: %+v", reason, res.Events)
	}
}

func TestPrePushRequiredGitReadsFailClosed(t *testing.T) {
	repo := pushTestRepo(t)
	base := pushTestCommit(t, repo, "base.txt", "base\n", "base")
	head := pushTestCommit(t, repo, "change.txt", "change\n", "update")
	rng := base + ".." + head
	cases := []struct {
		name, reason string
		inject       func(*pushGitReads)
	}{
		{"log", "git log", func(r *pushGitReads) {
			r.messages = func(string, []string) (string, bool) { return "sensitive-partial-output", false }
		}},
		{"show", "git show", func(r *pushGitReads) {
			r.diff = func(string, string) (string, bool) { return "sensitive-partial-output", false }
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reads := realPushReads()
			tc.inject(&reads)
			res := prePushWithGit(Options{ExplicitCwd: repo, Range: &rng}, nil, time.Now, reads)
			assertIncompletePushBlocked(t, res, tc.reason)
			for _, ev := range res.Events {
				if strings.Contains(ev.Text, "scanned 1/1") {
					t.Fatalf("failed read counted as scanned: %+v", res.Events)
				}
			}
		})
	}
}

func pushInputFile(t *testing.T, text string) *os.File {
	t.Helper()
	p := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(p, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestPrePushStdinRevListFailureBlocks(t *testing.T) {
	repo := pushTestRepo(t)
	base := pushTestCommit(t, repo, "base.txt", "base\n", "base")
	head := pushTestCommit(t, repo, "a.txt", "a\n", "update")
	row := "refs/heads/main " + head + " refs/heads/main " + base + "\n"
	reads := realPushReads()
	reads.revList = func(string, ...string) ([]string, bool) { return []string{head}, false }
	res := prePushWithGit(Options{ExplicitCwd: repo}, pushInputFile(t, row), time.Now, reads)
	assertIncompletePushBlocked(t, res, "git rev-list")
}

func TestPrePushMalformedAndMissingRefInputBlocks(t *testing.T) {
	repo := pushTestRepo(t)
	base := pushTestCommit(t, repo, "base.txt", "base\n", "base")
	head := pushTestCommit(t, repo, "a.txt", "a\n", "update")
	valid := "refs/heads/main " + head + " refs/heads/main " + base + "\n"
	for name, input := range map[string]string{
		"truncated":            "refs/heads/main " + head,
		"extra field":          valid[:len(valid)-1] + " sensitive-partial-output\n",
		"invalid oid":          "refs/heads/main --all refs/heads/main " + base + "\n",
		"valid then malformed": valid + "sensitive-partial-output",
	} {
		t.Run(name, func(t *testing.T) {
			res := prePush(Options{ExplicitCwd: repo}, pushInputFile(t, input), time.Now)
			assertIncompletePushBlocked(t, res, "malformed pre-push input")
		})
	}
	res := prePush(Options{ExplicitCwd: repo}, pushInputFile(t, "refs/heads/main "+head+" refs/heads/main "+strings.Repeat("a", 40)+"\n"), time.Now)
	assertIncompletePushBlocked(t, res, "git rev-list")
}

func TestPrePushIncompletePipeAndReadErrorBlock(t *testing.T) {
	repo := pushTestRepo(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	// No EOF: even a pipe with zero currently available bytes is not verified-empty.
	res := prePush(Options{ExplicitCwd: repo}, r, time.Now)
	assertIncompletePushBlocked(t, res, "pre-push input")
	closed := pushInputFile(t, "")
	_ = closed.Close()
	res = prePush(Options{ExplicitCwd: repo}, closed, time.Now)
	assertIncompletePushBlocked(t, res, "pre-push input")
}

func TestPrePushValidDeletionAndEmptyInputStillPass(t *testing.T) {
	repo := pushTestRepo(t)
	sha := pushTestCommit(t, repo, "base.txt", "base\n", "base")
	inputs := []string{"", "(delete) " + strings.Repeat("0", 40) + " refs/heads/main " + sha + "\n"}
	for _, input := range inputs {
		res := prePush(Options{ExplicitCwd: repo}, pushInputFile(t, input), time.Now)
		if res.ExitCode != 0 || len(res.Events) != 1 || !strings.Contains(res.Events[0].Text, "0 commits to scan") {
			t.Fatalf("verified-empty input must pass: %+v", res)
		}
	}
}

func TestPrePushCompleteRowWithoutEOFIsIncomplete(t *testing.T) {
	repo := pushTestRepo(t)
	base := pushTestCommit(t, repo, "base.txt", "base\n", "base")
	head := pushTestCommit(t, repo, "a.txt", "a\n", "update")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	// A complete first row is not proof that all ref updates were received.
	row := "refs/heads/main " + head + " refs/heads/main " + base + "\n"
	if _, err := w.WriteString(row); err != nil {
		t.Fatal(err)
	}
	res := prePush(Options{ExplicitCwd: repo}, r, time.Now)
	assertIncompletePushBlocked(t, res, "pre-push input")
}

func TestPrePushFinalReadExceedsBudget(t *testing.T) {
	repo := pushTestRepo(t)
	base := pushTestCommit(t, repo, "base.txt", "base\n", "base")
	head := pushTestCommit(t, repo, "a.txt", "a\n", "update")
	rng := base + ".." + head
	clock := time.Unix(1000, 0)
	reads := realPushReads()
	reads.diff = func(root, sha string) (string, bool) {
		clock = clock.Add(11 * time.Second)
		return git.CommitDiffZeroContext(root, sha)
	}
	res := prePushWithGit(Options{ExplicitCwd: repo, Range: &rng, BudgetS: 10}, nil, func() time.Time { return clock }, reads)
	assertIncompletePushBlocked(t, res, "exceeded 10s scan budget")
}
