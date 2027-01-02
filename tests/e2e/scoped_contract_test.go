package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScopedGoRunOnlyFrontendAndStopLifecycle(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "scoped frontend repo"))
	marker := filepath.Join(t.TempDir(), "backend-ran")
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/scoped\n\ngo 1.22\n")
	writeFile(t, filepath.Join(repo, "frontend", "app.go"), "package frontend\n\nfunc Value() int { return 1 }\n")
	writeGoTest(t, filepath.Join(repo, "frontend", "app_test.go"), "frontend", "")
	writeFile(t, filepath.Join(repo, "backend", "app.go"), "package backend\n\nfunc Value() int { return 1 }\n")
	writeFile(t, filepath.Join(repo, "backend", "app_test.go"), `package backend

import (
	"os"
	"testing"
)

func TestMarker(t *testing.T) {
	path := os.Getenv("DFS_SCOPED_BACKEND_MARKER")
	if path == "" {
		t.Fatal("missing DFS_SCOPED_BACKEND_MARKER")
	}
	if err := os.WriteFile(path, []byte("ran"), 0o644); err != nil {
		t.Fatal(err)
	}
}
`)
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

	env := goHermeticEnv()
	env["DFS_SCOPED_BACKEND_MARKER"] = marker
	opts := []cliOption{
		withEnv(env),
		withUnset("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"),
		withTimeout(180 * time.Second),
	}
	stopArgs := []string{"check", "--mode", "stop"}

	baseline := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, baseline.Stdout, "verified: all @ tree ", "baseline full receipt line")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("baseline full suite must run the backend marker test: %v", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(repo, "frontend", "app.go"), "package frontend\n\nfunc Value() int { return 2 }\n")

	scoped := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, scoped.Stdout, "verified: scoped:frontend @ tree ", "scoped run receipt line")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("scoped frontend run must not run backend suite (marker err=%v):\n%s", err, scoped.Stdout)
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
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("second scoped run must not run backend suite (marker err=%v):\n%s", err, rerun.Stdout)
	}
	runCLI(t, repo, 0, stopArgs, opts...)
}

func TestScopedDocsOnlyReceiptAndUncoveredFallback(t *testing.T) {
	e2eParallel(t)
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

	opts := []cliOption{
		withEnv(goHermeticEnv()),
		withUnset("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"),
		withTimeout(180 * time.Second),
	}
	stopArgs := []string{"check", "--mode", "stop"}

	baseline := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, baseline.Stdout, "verified: all @ tree ", "baseline full receipt line")

	writeFile(t, filepath.Join(repo, "docs", "guide.md"), "# Updated guide\n")

	docsRun := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, docsRun.Stdout, "verified: scoped:docs-only @ tree ", "docs-only receipt line")
	if target := receiptState(t, repo)["target"]; target != "scoped:docs-only" {
		t.Fatalf("docs-only receipt target = %v, want scoped:docs-only", target)
	}
	runCLI(t, repo, 0, stopArgs, opts...)

	writeFile(t, filepath.Join(repo, "extra.go"), "package docs\n\nfunc Extra() int { return 1 }\n")
	fallback := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, fallback.Stdout, "verified: all @ tree ", "uncovered fallback receipt line")
	requireContains(t, fallback.Stdout, "scoped fallback to full suite: unmatched changed path: extra.go", "fallback notice line")
	if target := receiptState(t, repo)["target"]; target != "all" {
		t.Fatalf("fallback receipt target = %v, want all", target)
	}
	runCLI(t, repo, 0, stopArgs, opts...)
}
