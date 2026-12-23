package e2e

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScopedGoRunOnlyFrontendAndStopLifecycle(t *testing.T) {
	repo := initRepo(t, filepath.Join(t.TempDir(), "scoped frontend repo"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/scoped\n\ngo 1.22\n")
	writeFile(t, filepath.Join(repo, "frontend", "app.go"), "package frontend\n\nfunc Value() int { return 1 }\n")
	writeGoTest(t, filepath.Join(repo, "frontend", "app_test.go"), "frontend", "")
	writeFile(t, filepath.Join(repo, "backend", "app.go"), "package backend\n\nfunc Value() int { return 1 }\n")
	writeGoTest(t, filepath.Join(repo, "backend", "app_test.go"), "backend", "backend sentinel")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[tests.scopes]

[[tests.scopes.rules]]
name = "frontend"
paths = ["frontend/**"]
command = ["go", "test", "./frontend/..."]

[[tests.scopes.rules]]
name = "backend"
paths = ["backend/**"]
command = ["go", "test", "./backend/..."]
`)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "seed multi-suite repo")

	writeFile(t, filepath.Join(repo, "frontend", "app.go"), "package frontend\n\nfunc Value() int { return 2 }\n")
	opts := []cliOption{
		withEnv(goHermeticEnv()),
		withUnset("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"),
		withTimeout(180 * time.Second),
	}
	stopArgs := []string{"check", "--mode", "stop"}

	scoped := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, scoped.Stdout, "verified: scoped:frontend @ tree ", "scoped run receipt line")
	if strings.Contains(scoped.Stdout, "backend sentinel") {
		t.Fatalf("scoped frontend run must not run backend suite:\n%s", scoped.Stdout)
	}
	if target := receiptState(t, repo)["target"]; target != "scoped:frontend" {
		t.Fatalf("scoped receipt target = %v, want scoped:frontend", target)
	}
	runCLI(t, repo, 0, stopArgs, opts...)

	writeFile(t, filepath.Join(repo, "frontend", "app.go"), "package frontend\n\nfunc Value() int { return 3 }\n")
	stale := runCLI(t, repo, 1, stopArgs, opts...)
	requireTwoLineBlock(t, stale.Stderr)
	requireContains(t, stale.Stderr, "does not match the last verified tree", "mutated scoped receipt block")

	rerun := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, rerun.Stdout, "verified: scoped:frontend @ tree ", "second scoped run")
	runCLI(t, repo, 0, stopArgs, opts...)
}

func TestScopedDocsOnlyReceiptAndUncoveredFallback(t *testing.T) {
	repo := initRepo(t, filepath.Join(t.TempDir(), "scoped docs repo"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/docs\n\ngo 1.22\n")
	writeFile(t, filepath.Join(repo, "backend", "app.go"), "package backend\n\nfunc Value() int { return 1 }\n")
	writeGoTest(t, filepath.Join(repo, "backend", "app_test.go"), "backend", "")
	writeFile(t, filepath.Join(repo, "docs", "guide.md"), "# Guide\n")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[tests.scopes]
allow_no_tests = true
no_test_paths = ["docs/**", "README.md"]

[[tests.scopes.rules]]
name = "backend"
paths = ["backend/**"]
command = ["go", "test", "./backend/..."]
`)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "seed docs-only repo")

	writeFile(t, filepath.Join(repo, "docs", "guide.md"), "# Updated guide\n")
	opts := []cliOption{
		withEnv(goHermeticEnv()),
		withUnset("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"),
		withTimeout(180 * time.Second),
	}
	stopArgs := []string{"check", "--mode", "stop"}

	docsRun := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, docsRun.Stdout, "verified: scoped:docs-only @ tree ", "docs-only receipt line")
	if target := receiptState(t, repo)["target"]; target != "scoped:docs-only" {
		t.Fatalf("docs-only receipt target = %v, want scoped:docs-only", target)
	}
	runCLI(t, repo, 0, stopArgs, opts...)

	writeFile(t, filepath.Join(repo, "extra.go"), "package docs\n\nfunc Extra() int { return 1 }\n")
	fallback := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, fallback.Stdout, "verified: all @ tree ", "uncovered fallback receipt line")
	if target := receiptState(t, repo)["target"]; target != "all" {
		t.Fatalf("fallback receipt target = %v, want all", target)
	}
	runCLI(t, repo, 0, stopArgs, opts...)
}
