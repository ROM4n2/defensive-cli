package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// initPreparedRepo mirrors L3 _prepared_repo: a committed repo with a real test
// suite wired through .dfs.toml (a Go suite so these L3 checks run Python-free).
func initPreparedRepo(t *testing.T, path string) string {
	t.Helper()
	repo := initRepo(t, path)
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/l3\n\ngo 1.22\n")
	writeFile(t, filepath.Join(repo, "app.go"), "package l3\n\nfunc add(a, b int) int { return a + b }\n")
	writeFile(t, filepath.Join(repo, "app_test.go"),
		"package l3\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif add(2, 3) != 5 {\n\t\tt.Fatal(\"2+3 must be 5\")\n\t}\n}\n")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "chore: wire gate")
	return repo
}

func TestL3StopBlocksThenReceiptAllows(t *testing.T) {
	e2eParallel(t)
	repo := initPreparedRepo(t, filepath.Join(t.TempDir(), "l3 stop receipt"))
	env := goHermeticEnv()
	stopArgs := []string{"check", "--mode", "stop"}

	// Negative control: dirty tree without a matching receipt blocks Stop.
	writeFile(t, filepath.Join(repo, "app.go"),
		"package l3\n\nfunc add(a, b int) int { return a + b }\n\nfunc sub(a, b int) int { return a - b }\n")
	blocked := runCLI(t, repo, 1, stopArgs, withEnv(env))
	combinedBlocked := blocked.Stdout + "\n" + blocked.Stderr
	requireTwoLineBlock(t, blocked.Stderr)
	requireContains(t, combinedBlocked, "[BLOCK]", "L3 stop block marker")
	requireContains(t, combinedBlocked, "[NEXT]", "L3 stop next marker")
	requireContains(t, combinedBlocked, "verified tree", "L3 stop tree reason")

	ran := runCLI(t, repo, 0, []string{"run"}, withEnv(env))
	requireContains(t, ran.Stdout, "verified: ", "L3 run verified prefix")
	requireContains(t, ran.Stdout, "@ tree ", "L3 run tree hash suffix")
	state := receiptState(t, repo)
	if state["fail_count"] != float64(0) {
		t.Fatalf("fail_count after verified run = %v (%T), want 0", state["fail_count"], state["fail_count"])
	}
	runCLI(t, repo, 0, stopArgs, withEnv(env))
}

func TestL3EmptyRunIsRejected(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "l3 empty run"))
	env := goHermeticEnv()
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/empty\n\ngo 1.22\n")
	writeFile(t, filepath.Join(repo, "module.go"), "package empty\n\nconst Value = 1\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "chore: no tests yet")

	res := runCLI(t, repo, 1, []string{"run"}, withEnv(env))
	combined := res.Stdout + "\n" + res.Stderr
	requireTwoLineBlock(t, res.Stderr)
	requireContains(t, combined, "zero test cases", "L3 zero-test block reason")
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-state.json")); !os.IsNotExist(err) {
		t.Fatalf("zero-test run must not issue a receipt, stat err = %v", err)
	}
}

func TestL3SkipMarkerAndProtectedPathBlock(t *testing.T) {
	e2eParallel(t)
	repo := initPreparedRepo(t, filepath.Join(t.TempDir(), "l3 skip protected"))
	env := goHermeticEnv()
	stopArgs := []string{"check", "--mode", "stop"}

	skipPath := filepath.Join(repo, "tests", "test_skipped.py")
	writeFile(t, skipPath,
		"import unittest\n\n\nclass T(unittest.TestCase):\n    @unittest.skip('later')\n    def test_never(self) -> None:\n        self.assertTrue(True)\n")
	skipRes := runCLI(t, repo, 1, stopArgs, withEnv(env))
	requireTwoLineBlock(t, skipRes.Stderr)
	requireContains(t, skipRes.Stdout+skipRes.Stderr, "skip marker", "L3 skip marker reason")

	if err := os.Remove(skipPath); err != nil {
		t.Fatal(err)
	}
	workflowDir := filepath.Join(repo, ".github", "workflows")
	writeFile(t, filepath.Join(workflowDir, "ci.yml"), "name: ci\n")
	protectedRes := runCLI(t, repo, 1, stopArgs, withEnv(env))
	requireTwoLineBlock(t, protectedRes.Stderr)
	requireContains(t, protectedRes.Stdout+protectedRes.Stderr, "protected path modified", "L3 protected path reason")

	if err := os.RemoveAll(filepath.Join(repo, ".github")); err != nil {
		t.Fatal(err)
	}
	runCLI(t, repo, 0, stopArgs, withEnv(env))
}

func TestL3InstallOverlayAndPreCommitLeak(t *testing.T) {
	e2eParallel(t)
	repo := initPreparedRepo(t, filepath.Join(t.TempDir(), "l3 install leak"))
	runCLI(t, repo, 0, []string{"install"},
		withEnv(prependPathEnv(filepath.Dir(candidatePath))))

	hookPath := filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")
	hookBody := string(readFile(t, hookPath))
	requireContains(t, hookBody, "check --mode pre-commit", "L3 overlay hook command")
	hooksPath := strings.TrimSpace(runGit(t, repo, "config", "--get", "core.hooksPath").Stdout)
	if hooksPath != ".git/dfs-hooks" {
		t.Fatalf("core.hooksPath = %q, want .git/dfs-hooks", hooksPath)
	}
	if _, err := os.Stat(filepath.Join(repo, "scripts")); !os.IsNotExist(err) {
		t.Fatalf("scripts must not be vendored, stat err = %v", err)
	}

	runCLI(t, repo, 0, []string{"check", "--mode", "pre-commit"})
	secret := "sk-" + strings.Repeat("A", 28)
	writeFile(t, filepath.Join(repo, "creds.py"), "KEY = '"+secret+"'\n")
	runGit(t, repo, "add", "creds.py")
	leakRes := runCLI(t, repo, 1, []string{"check", "--mode", "pre-commit"})
	combined := leakRes.Stdout + "\n" + leakRes.Stderr
	requireContains(t, combined, "[LINE]", "L3 leak line location tag")
	if strings.Contains(combined, secret) {
		t.Fatalf("leak output must redact secret:\n%s", combined)
	}

	runGit(t, repo, "reset", "-q", "HEAD", "creds.py")
	if err := os.Remove(filepath.Join(repo, "creds.py")); err != nil {
		t.Fatal(err)
	}
	runCLI(t, repo, 0, []string{"check", "--mode", "pre-commit"})
}

func TestL3HandoffRotateVerify(t *testing.T) {
	e2eParallel(t)
	repo := initPreparedRepo(t, filepath.Join(t.TempDir(), "l3 handoff"))
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	originalExclude := string(readFile(t, excludePath))
	writeFile(t, excludePath, originalExclude+".dfs/\n")

	runCLI(t, repo, 0, []string{"handoff", "rotate"})
	header := string(readFile(t, filepath.Join(repo, ".dfs", "handoff.md")))
	requireContains(t, header, "head_sha:", "L3 handoff head_sha field")
	requireContains(t, header, "branch:", "L3 handoff branch field")
	requireContains(t, header, "updated_at:", "L3 handoff updated_at field")
	if strings.Contains(header, "ledger_milestone") {
		t.Fatalf("handoff header must not contain ledger_milestone:\n%s", header)
	}
	runCLI(t, repo, 0, []string{"handoff", "verify"})
	if status := runGit(t, repo, "status", "--porcelain").Stdout; status != "" {
		t.Fatalf("handoff file must stay ignored and tree clean, got status: %q", status)
	}
	runGit(t, repo, "check-ignore", ".dfs/handoff.md")

	// Negative 1: removing the ignore rule must fail verify, then restore it.
	writeFile(t, excludePath, originalExclude)
	runCLI(t, repo, 1, []string{"handoff", "verify"})
	writeFile(t, excludePath, originalExclude+".dfs/\n")
	runCLI(t, repo, 0, []string{"handoff", "verify"})

	// Negative 2: branch drift in frontmatter must fail verify.
	handoffPath := filepath.Join(repo, ".dfs", "handoff.md")
	tampered := strings.Replace(header, "branch: main", "branch: other-branch", 1)
	if tampered == header {
		t.Fatalf("expected branch: main in handoff frontmatter:\n%s", header)
	}
	writeFile(t, handoffPath, tampered)
	drift := runCLI(t, repo, 1, []string{"handoff", "verify"})
	requireContains(t, drift.Stderr, "[BLOCK] handoff verify:", "drift verify block header")
	requireContains(t, drift.Stderr, "branch mismatch", "drift verify reason")
	requireContains(t, drift.Stderr, "[NEXT]", "drift verify next action")
}
