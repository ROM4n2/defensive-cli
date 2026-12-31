package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func seedFilterGoRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/filterdemo\n\ngo 1.26\n",
		"demo_test.go": `package filterdemo
import (
	"os"
	"testing"
)
func TestAlpha(t *testing.T) {}
func TestBeta(t *testing.T) {
	if os.Getenv("FORCE_BETA_FAIL") == "1" {
		t.Fatal("beta failed")
	}
}
`,
		".dfs.toml": "[tests]\ncommand = [\"go\", \"test\", \"-count=1\", \"./...\"]\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.invalid"},
		{"add", "."},
		{"commit", "-qm", "seed filter repo"},
	} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return repo
}

func TestLockRunReceiptHintDiffersForTargetedRuns(t *testing.T) {
	repo := seedFilterGoRepo(t)
	gitDir := filepath.Join(repo, ".git")
	held, err := storage.LockReceipt(gitDir)
	if err != nil {
		t.Fatalf("LockReceipt: %v", err)
	}
	defer held.Close()

	_, _, bareErr := lockRunReceipt(repo, false)
	if bareErr == nil || !strings.Contains(bareErr.Reason, "receipt transaction unavailable") {
		t.Fatalf("expected bare lock block, got %+v", bareErr)
	}
	if strings.Contains(bareErr.Action, "separate worktree") {
		t.Fatalf("bare lock action should stay concise: %q", bareErr.Action)
	}

	_, _, tgtErr := lockRunReceipt(repo, true)
	if tgtErr == nil || !strings.Contains(tgtErr.Reason, "receipt transaction unavailable") {
		t.Fatalf("expected targeted lock block, got %+v", tgtErr)
	}
	for _, want := range []string{"serializes per-worktree", "native test command", "separate worktree"} {
		if !strings.Contains(tgtErr.Action, want) {
			t.Fatalf("targeted lock action missing %q: %q", want, tgtErr.Action)
		}
	}
}

func TestRunFilterTargetedZeroTestsAndFailureInvalidation(t *testing.T) {
	repo := seedFilterGoRepo(t)
	allTarget := "./..."

	// 1. Filter on ./... still stays KindTargeted and issues no receipt.
	res := Run(Options{ExplicitCwd: repo, Target: &allTarget, Filter: "TestAlpha"})
	if res.ExitCode != 0 || res.Kind != KindTargeted || !strings.Contains(res.Scope, "--filter TestAlpha") {
		t.Fatalf("filtered ./... = %+v, want exit 0 targeted", res)
	}
	assertNoReceipt(t, repo)

	// 2. Zero matching tests blocks (#104).
	zero := Run(Options{ExplicitCwd: repo, Filter: "TestNoSuchMatch"})
	if zero.ExitCode != 1 || zero.Kind != KindBlocked {
		t.Fatalf("zero-match filter must block (#104), got %+v", zero)
	}

	// 3. Full run signs receipt; failing filtered run revokes it (#103).
	full := Run(Options{ExplicitCwd: repo})
	if full.ExitCode != 0 || full.Kind != KindVerified {
		t.Fatalf("full run failed: %+v", full)
	}
	t.Setenv("FORCE_BETA_FAIL", "1")
	failed := Run(Options{ExplicitCwd: repo, Filter: "TestBeta"})
	if failed.ExitCode != 1 || failed.Kind != KindBlocked {
		t.Fatalf("expected filtered failure, got %+v", failed)
	}
	if !strings.Contains(failed.Action, "dfs-cli run --filter TestBeta") || strings.Contains(failed.Action, "(--filter") || strings.Contains(failed.Action, "run all ") {
		t.Fatalf("filtered failure [NEXT] must be runnable command, got %q", failed.Action)
	}
	state := storage.Load(storage.StatePath(filepath.Join(repo, ".git")))
	if state.TreeHash != "" {
		t.Fatalf("filtered failure must revoke same-tree receipt (#103), got %+v", state)
	}
	// Passing filtered run must NOT clear dfs-scope-invalidated (#117).
	t.Setenv("FORCE_BETA_FAIL", "")
	if !storage.ScopeBaselineInvalidated(filepath.Join(repo, ".git")) {
		t.Fatal("expected dfs-scope-invalidated after filtered failure")
	}
	okPass := Run(Options{ExplicitCwd: repo, Filter: "TestAlpha"})
	if okPass.ExitCode != 0 || okPass.Kind != KindTargeted {
		t.Fatalf("expected targeted pass, got %+v", okPass)
	}
	if !storage.ScopeBaselineInvalidated(filepath.Join(repo, ".git")) {
		t.Fatal("passing filtered run must NOT clear dfs-scope-invalidated (#117)")
	}
}

func TestApplyRunFilterRequiresMatchedNodeScript(t *testing.T) {
	unmatched := t.TempDir()
	pkgUnmatched := `{"scripts":{"test":"vitest run -t existing"},"devDependencies":{"vitest":"^2.0.0"}}`
	if err := os.WriteFile(filepath.Join(unmatched, "package.json"), []byte(pkgUnmatched), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, fail := applyRunFilter(unmatched, "node", []string{"npm", "test"}, "foo"); fail == nil || !strings.Contains(fail.Reason, "not supported") {
		t.Fatalf("unmatched scripts.test must fail closed, got argv=%v fail=%+v", got, fail)
	}

	matched := t.TempDir()
	pkgMatched := `{"scripts":{"test":"vitest run"},"devDependencies":{"vitest":"^2.0.0"}}`
	if err := os.WriteFile(filepath.Join(matched, "package.json"), []byte(pkgMatched), 0o644); err != nil {
		t.Fatal(err)
	}
	got, fail := applyRunFilter(matched, "node", []string{"npm", "test"}, "foo")
	if fail != nil || strings.Join(got, " ") != "npm test -- -t foo" {
		t.Fatalf("matched vitest script failed: argv=%v fail=%+v", got, fail)
	}
}

func TestRunFilterRejectsOpaqueCommand(t *testing.T) {
	repo := seedFilterGoRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests]\ncommand = [\"make\", \"test\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := Run(Options{ExplicitCwd: repo, Filter: "TestAlpha"})
	if res.ExitCode != 1 || !strings.Contains(res.Reason, "not supported") {
		t.Fatalf("opaque filtered run should fail closed, got %+v", res)
	}
}
