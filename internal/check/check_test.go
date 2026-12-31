package check

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func initCheckRepo(t *testing.T, tomlBody string) string {
	t.Helper()
	repo := t.TempDir()
	gitConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+gitConfig)
	runGit := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repo}, args...)...)
		command.Env = env
		if combined, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, combined)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test User")
	runGit("config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte(tomlBody), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".dfs.toml")
	runGit("commit", "-m", "chore: seed config")
	return repo
}

func writeRepoFile(t *testing.T, repo, rel, body string) {
	t.Helper()
	path := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStopUsesConfiguredGateRules(t *testing.T) {
	repo := initCheckRepo(t, `[gate]
max_files = 1
max_stop_failures = 2
protected_paths = ["secrets/**"]
skip_markers = ["NOQA"]
`)
	clean := Stop(Options{ExplicitCwd: repo})
	if !clean.Allowed || clean.ExitCode != 0 {
		t.Fatalf("clean stop = %+v", clean)
	}

	writeRepoFile(t, repo, "secrets/key.txt", "secret\n")
	blocked := Stop(Options{ExplicitCwd: repo})
	if blocked.Allowed || blocked.Reason != "protected path modified: secrets/key.txt" {
		t.Fatalf("protected stop = %+v", blocked)
	}
	if !blocked.Retry || !strings.HasSuffix(blocked.Action, "(attempt 1/2).") {
		t.Fatalf("protected action = %q retry=%v", blocked.Action, blocked.Retry)
	}
	if err := os.Remove(filepath.Join(repo, "secrets", "key.txt")); err != nil {
		t.Fatal(err)
	}
	if reset := Stop(Options{ExplicitCwd: repo}); !reset.Allowed {
		t.Fatalf("clean stop after removing secret = %+v", reset)
	}

	writeRepoFile(t, repo, "a.txt", "A\n")
	writeRepoFile(t, repo, "b.txt", "B\n")
	budget := Stop(Options{ExplicitCwd: repo})
	if budget.Allowed || !strings.Contains(budget.Reason, "diff budget exceeded: 2 file(s) / 2 line(s) (limit 1 / 900)") {
		t.Fatalf("budget stop = %+v", budget)
	}
	escalated := Stop(Options{ExplicitCwd: repo})
	if escalated.Allowed || escalated.Retry || !strings.HasSuffix(escalated.Reason, "— 2 consecutive blocks") {
		t.Fatalf("escalated stop = %+v", escalated)
	}
	if escalated.Action != "do not modify files again; stop and report the blocker to the user now." {
		t.Fatalf("escalated action = %q", escalated.Action)
	}
	if err := os.Remove(filepath.Join(repo, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "b.txt")); err != nil {
		t.Fatal(err)
	}
	if reset := Stop(Options{ExplicitCwd: repo}); !reset.Allowed {
		t.Fatalf("clean stop after removing budget files = %+v", reset)
	}

	writeRepoFile(t, repo, "dirty.txt", "x = 1  # NOQA\n")
	skip := Stop(Options{ExplicitCwd: repo})
	if skip.Allowed || skip.Reason != "newly added skip marker: dirty.txt:1: 'NOQA'" {
		t.Fatalf("skip stop = %+v", skip)
	}
}

func TestStopReportsStatusAndDecisionTreeHash(t *testing.T) {
	repo := initCheckRepo(t, "[tests]\ncommand = [\"pytest\", \"-q\"]\n")
	if got := Stop(Options{ExplicitCwd: repo}); got.Status != "clean" {
		t.Fatalf("clean status = %+v", got)
	}
	writeRepoFile(t, repo, ".dfs/notes.md", "note\n")
	if got := Stop(Options{ExplicitCwd: repo}); got.Status != "clean" {
		t.Fatalf("private-only status = %+v", got)
	}
	writeRepoFile(t, repo, "work.txt", "value\n")
	blocked := Stop(Options{ExplicitCwd: repo})
	if blocked.Status != "blocked" || !blocked.Retry {
		t.Fatalf("blocked status = %+v", blocked)
	}
	tree, ok := git.WorktreeTreeHash(repo)
	if !ok {
		t.Fatal("worktree tree hash failed")
	}
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("git dir failed")
	}
	if err := storage.Save(filepath.Join(gitDir, storage.StateFileName),
		storage.Record{TreeHash: tree, Target: "all"}); err != nil {
		t.Fatal(err)
	}
	if passed := Stop(Options{ExplicitCwd: repo}); passed.Status != "pass" || passed.TreeHash != tree {
		t.Fatalf("pass status = %+v, want tree %s", passed, tree)
	}

	invalid := initCheckRepo(t, "[tests\ncommand = 1\n")
	if got := Stop(Options{ExplicitCwd: invalid}); got.Status != "unavailable" {
		t.Fatalf("invalid config status = %+v", got)
	}

	saveFail := initCheckRepo(t, "[tests]\ncommand = [\"pytest\", \"-q\"]\n")
	writeRepoFile(t, saveFail, "dirty.txt", "x\n")
	saveGitDir, ok := git.Dir(saveFail)
	if !ok {
		t.Fatal("save-fail git dir failed")
	}
	if err := os.Mkdir(filepath.Join(saveGitDir, storage.StateFileName), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Stop(Options{ExplicitCwd: saveFail}); got.Status != "unavailable" || got.ExitCode != 1 {
		t.Fatalf("state save failure status = %+v", got)
	}
}

func TestRequireAcceptanceLifecycle(t *testing.T) {
	repo := initCheckRepo(t, `[tests]
acceptance_command = ["python", "-c", "print('1 passed')"]
`)
	missing := RequireAcceptance(Options{ExplicitCwd: repo})
	if missing.ExitCode != 1 || missing.Reason != "no acceptance receipt matches this worktree." {
		t.Fatalf("missing acceptance = %+v", missing)
	}
	if missing.Action != "run `dfs-cli run --acceptance` to execute the repository's acceptance command." {
		t.Fatalf("missing acceptance action = %q", missing.Action)
	}

	tree, ok := git.WorktreeTreeHash(repo)
	if !ok {
		t.Fatal("cannot compute tree hash")
	}
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}
	command := []string{"python", "-c", "print('1 passed')"}
	record := storage.Record{
		TreeHash: tree, Target: "acceptance", VerifiedAt: "2026-12-21T00:00:00+00:00",
		AcceptanceKey: receipt.AcceptanceKey(tree, command),
	}
	if err := storage.Save(filepath.Join(gitDir, storage.StateFileName), record); err != nil {
		t.Fatal(err)
	}
	accepted := RequireAcceptance(Options{ExplicitCwd: repo})
	wantPass := fmt.Sprintf("[PASS] acceptance: current worktree %s has a local acceptance receipt.", tree[:10])
	if accepted.ExitCode != 0 || accepted.Pass != wantPass {
		t.Fatalf("accepted = %+v, want pass %q", accepted, wantPass)
	}

	writeRepoFile(t, repo, "changed.txt", "value\n")
	stale := RequireAcceptance(Options{ExplicitCwd: repo})
	if stale.ExitCode != 1 || stale.Reason != "no acceptance receipt matches this worktree." {
		t.Fatalf("stale acceptance = %+v", stale)
	}
}

func TestConfigErrorsAndMissingAcceptanceCommand(t *testing.T) {
	noAcceptance := initCheckRepo(t, `[tests]
command = ["pytest", "-q"]
`)
	result := RequireAcceptance(Options{ExplicitCwd: noAcceptance})
	if result.ExitCode != 1 || result.Reason != "no repository acceptance command is configured." {
		t.Fatalf("missing command result = %+v", result)
	}
	if result.Action != "configure `[tests] acceptance_command` in .dfs.toml." {
		t.Fatalf("missing command action = %q", result.Action)
	}

	invalid := initCheckRepo(t, "[tests\ncommand = 1\n")
	stop := Stop(Options{ExplicitCwd: invalid})
	if stop.Allowed || !strings.Contains(stop.Reason, "not valid TOML") {
		t.Fatalf("invalid config stop = %+v", stop)
	}
	if stop.Action != "fix .dfs.toml (run `dfs-cli inspect --schema` for valid keys) and re-run `dfs-cli check`." {
		t.Fatalf("invalid config action = %q", stop.Action)
	}
	acceptance := RequireAcceptance(Options{ExplicitCwd: invalid})
	if acceptance.ExitCode != 1 || !strings.Contains(acceptance.Reason, "not valid TOML") {
		t.Fatalf("invalid config acceptance = %+v", acceptance)
	}
}

func TestStopPreservesProvenanceOnFailCountIncrement(t *testing.T) {
	repo := initCheckRepo(t, "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n")
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("git dir failed")
	}
	summary := &storage.ImpactSummary{
		Ran:      3,
		Reused:   5,
		Total:    8,
		Units:    []string{"internal/config"},
		Triggers: []string{"e2e-cli"},
	}
	initial := storage.Record{
		TreeHash:      strings.Repeat("a", 40),
		Target:        "impact:3/8",
		VerifiedAt:    "2026-12-24T00:00:00+00:00",
		FailCount:     0,
		AcceptanceKey: "acc-key",
		Source:        "mixed",
		BaselineTree:  strings.Repeat("b", 40),
		ImpactSummary: summary,
	}
	statePath := storage.StatePath(gitDir)
	if err := storage.Save(statePath, initial); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, repo, "dirty.go", "package dirty\n")
	blocked := Stop(Options{ExplicitCwd: repo})
	if blocked.Allowed || blocked.ExitCode != 1 {
		t.Fatalf("expected stop block, got %+v", blocked)
	}
	after, err := storage.ReadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	want := initial
	want.FailCount = 1
	if !reflect.DeepEqual(after, want) {
		t.Fatalf("stop dropped provenance:\n got: %+v\nwant: %+v", after, want)
	}
}

func TestStopCleanResetsFailCountWithoutTreeHash(t *testing.T) {
	repo := initCheckRepo(t, "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n")
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("git dir failed")
	}
	statePath := storage.StatePath(gitDir)
	if err := storage.Save(statePath, storage.Record{FailCount: 2}); err != nil {
		t.Fatal(err)
	}
	res := Stop(Options{ExplicitCwd: repo})
	if res.ExitCode != 0 || !res.Allowed || res.Status != StatusClean || res.TreeHash != "" {
		t.Fatalf("clean stop = %+v, want allow/clean with empty TreeHash", res)
	}
	after, err := storage.ReadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if after.FailCount != 0 {
		t.Fatalf("expected FailCount reset to 0, got %d", after.FailCount)
	}
}
