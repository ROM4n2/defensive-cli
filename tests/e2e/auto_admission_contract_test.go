package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func seedAutoGoRepo(t *testing.T) string {
	t.Helper()
	repo := initRepo(t, filepath.Join(t.TempDir(), "auto-go"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/autogo\n\ngo 1.26\n")
	for _, pkg := range []string{"pkg/a", "pkg/b", "pkg/c", "pkg/d"} {
		name := filepath.Base(pkg)
		writeFile(t, filepath.Join(repo, pkg, name+".go"), fmt.Sprintf("package %s\nfunc Val() int { return 1 }\n", name))
		writeFile(t, filepath.Join(repo, pkg, name+"_test.go"), fmt.Sprintf("package %s\nimport \"testing\"\nfunc TestVal(t *testing.T) { _ = Val() }\n", name))
	}
	// C1: tests/e2e uses os/exec without importing pkg/a.
	writeFile(t, filepath.Join(repo, "tests/e2e/e2e_test.go"), `package e2e
import (
	"os/exec"
	"testing"
)
func TestExec(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatal(err)
	}
}
`)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed auto go repo")
	return repo
}

func TestAutoAdmissionGoZeroConfigAndSuspectGuard(t *testing.T) {
	repo := seedAutoGoRepo(t)
	opts := []cliOption{withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...), withTimeout(180 * time.Second)}
	gitDir := strings.TrimSpace(runGit(t, repo, "rev-parse", "--absolute-git-dir").Stdout)

	// 1. Cold zero-config run creates baseline silently (no [NOTE], no impact_fallback event).
	cold := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, cold.Stdout, "verified: all @ tree ", "cold auto run")
	if strings.Contains(cold.Stdout, "[NOTE]") {
		t.Fatalf("cold auto baseline init must not emit [NOTE]:\n%s", cold.Stdout)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "dfs-impact-baseline.json")); err != nil {
		t.Fatalf("expected auto baseline file: %v", err)
	}
	if eventsRaw, err := os.ReadFile(filepath.Join(gitDir, "dfs-cli-events.jsonl")); err == nil && strings.Contains(string(eventsRaw), "impact_fallback") {
		t.Fatalf("cold auto init must not log impact_fallback:\n%s", string(eventsRaw))
	}

	// 2. Edit prod file pkg/a/a.go -> impact selects pkg/a + C1 suspect tests/e2e (2/5).
	writeFile(t, filepath.Join(repo, "pkg/a/a.go"), "package a\nfunc Val() int { return 2 }\n")
	imp := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, imp.Stdout, "verified: impact:2/5 @ tree ", "auto impact includes suspect e2e")
	requireContains(t, imp.Stdout, "source=executed", "auto impact executed")

	// 3. Edit pkg/b/b_test.go while pkg/a/a.go is still dirty -> reuses pkg/a (reused=1),
	//    runs pkg/b + re-runs non-cacheable auto-suspect tests/e2e (3/5, source=mixed).
	writeFile(t, filepath.Join(repo, "pkg/b/b_test.go"), "package b\nimport \"testing\"\nfunc TestVal(t *testing.T) { if Val() != 1 { t.Fatal() } }\n")
	mixed := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, mixed.Stdout, "verified: impact:3/5 @ tree ", "auto impact keeps suspect e2e uncached")
	requireContains(t, mixed.Stdout, "source=mixed", "reuses pkg/a while rerunning suspect e2e")
	requireContains(t, mixed.Stdout, "reused=1", "exactly one unit reused")

	// 4. Restore pkg/a/a.go so only pkg/b/b_test.go differs from baseline -> skips auto-suspect (1/5, reused from step 3).
	writeFile(t, filepath.Join(repo, "pkg/a/a.go"), "package a\nfunc Val() int { return 1 }\n")
	testOnly := runCLI(t, repo, 0, []string{"run"}, opts...)
	if !strings.Contains(testOnly.Stdout, "reused: impact:1/5 @ tree ") {
		rawState, _ := os.ReadFile(filepath.Join(gitDir, "dfs-state.json"))
		rawDiff := runGit(t, repo, "status", "--porcelain").Stdout
		t.Fatalf("test-only skips auto-suspect:\nstdout=%s\ndiff=%s\nstate=%s", testOnly.Stdout, rawDiff, string(rawState))
	}

	// 5. Non-code .md change falls back to full suite.
	writeFile(t, filepath.Join(repo, "README.md"), "# docs\n")
	mdRun := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, mdRun.Stdout, "verified: all @ tree ", "markdown falls back to full")
	requireContains(t, mdRun.Stdout, "source=executed", "markdown executes full suite")

	// 6. --fresh and CI=1 bypass impact and run full.
	fresh := runCLI(t, repo, 0, []string{"run", "--fresh"}, opts...)
	requireContains(t, fresh.Stdout, "verified: all @ tree ", "fresh runs full")
	requireContains(t, fresh.Stdout, "source=executed", "fresh executed")

	ciOpts := append(append([]cliOption(nil), opts...), withEnv(map[string]string{"CI": "1"}))
	ci := runCLI(t, repo, 0, []string{"run"}, ciOpts...)
	requireContains(t, ci.Stdout, "verified: all @ tree ", "CI runs full")
	requireContains(t, ci.Stdout, "source=executed", "CI executed")
}

func TestAutoAdmissionOptOutAndConfigConflicts(t *testing.T) {
	for _, tc := range []struct {
		name string
		toml string
	}{
		{"mode-off", "[tests.impact]\nmode = \"off\"\n"},
		{"enabled-false", "[tests.impact]\nenabled = false\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := seedAutoGoRepo(t)
			writeFile(t, filepath.Join(repo, ".dfs.toml"), tc.toml)
			runGit(t, repo, "add", "-A")
			runGit(t, repo, "commit", "-qm", "opt out")
			gitDir := strings.TrimSpace(runGit(t, repo, "rev-parse", "--absolute-git-dir").Stdout)
			opts := []cliOption{withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...), withTimeout(180 * time.Second)}

			cold := runCLI(t, repo, 0, []string{"run"}, opts...)
			requireContains(t, cold.Stdout, "verified: all @ tree ", "opt-out cold full")
			if _, err := os.Stat(filepath.Join(gitDir, "dfs-impact-baseline.json")); !os.IsNotExist(err) {
				t.Fatalf("opt-out must not write impact baseline, stat err=%v", err)
			}

			writeFile(t, filepath.Join(repo, "pkg/a/a.go"), "package a\nfunc Val() int { return 9 }\n")
			second := runCLI(t, repo, 0, []string{"run"}, opts...)
			requireContains(t, second.Stdout, "verified: all @ tree ", "opt-out stays full")
		})
	}

	repo := seedAutoGoRepo(t)
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests.impact]\nenabled = false\nmode = \"on\"\n")
	blocked := runCLI(t, repo, 1, []string{"run"})
	requireTwoLineBlock(t, blocked.Stderr)
	requireContains(t, blocked.Stderr, "conflicts with", "contradictory config rejected")
}

func TestAutoAdmissionMixedAndNestedHonesty(t *testing.T) {
	// 1. Mixed root (go.mod + package.json) without [tests].command blocks.
	mixed := initRepo(t, filepath.Join(t.TempDir(), "mixed-root"))
	writeFile(t, filepath.Join(mixed, "go.mod"), "module example.com/mixed\n\ngo 1.26\n")
	writeFile(t, filepath.Join(mixed, "package.json"), `{"name":"web","scripts":{"test":"vitest run"}}`)
	writeFile(t, filepath.Join(mixed, "ok_test.go"), "package mixed\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")
	resMixed := runCLI(t, mixed, 1, []string{"run"})
	requireTwoLineBlock(t, resMixed.Stderr)
	requireContains(t, resMixed.Stderr, "go", "lists go ecosystem")
	requireContains(t, resMixed.Stderr, "node", "lists node ecosystem")
	requireContains(t, resMixed.Stderr, "inspect --toml", "action guides inspect --toml")

	// 2. Foreign marker (Cargo.toml) alone without [tests].command blocks.
	rust := initRepo(t, filepath.Join(t.TempDir(), "rust-only"))
	writeFile(t, filepath.Join(rust, "Cargo.toml"), "[package]\nname = \"demo\"\n")
	resRust := runCLI(t, rust, 1, []string{"run"})
	requireTwoLineBlock(t, resRust.Stderr)
	requireContains(t, resRust.Stderr, "Cargo.toml", "lists Cargo.toml marker")

	// 3. Nested non-Go manifest under Go root blocks.
	nested := initRepo(t, filepath.Join(t.TempDir(), "nested-node"))
	writeFile(t, filepath.Join(nested, "go.mod"), "module example.com/nested\n\ngo 1.26\n")
	writeFile(t, filepath.Join(nested, "ok_test.go"), "package nested\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")
	writeFile(t, filepath.Join(nested, "web/package.json"), `{"name":"web"}`)
	resNested := runCLI(t, nested, 1, []string{"run"})
	requireTwoLineBlock(t, resNested.Stderr)
	requireContains(t, resNested.Stderr, "web (node)", "lists nested manifest")

	// 4. Explicit [tests].command on mixed repo is NOT blocked.
	writeFile(t, filepath.Join(mixed, ".dfs.toml"), "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n")
	mixedOK := runCLI(t, mixed, 0, []string{"run"}, withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...))
	requireContains(t, mixedOK.Stdout, "verified: all @ tree ", "explicit command allowed on mixed repo")

	// 5. Pure multi-module Go without [tests].command is NOT blocked and runs full.
	multiGo := initRepo(t, filepath.Join(t.TempDir(), "multi-go"))
	writeFile(t, filepath.Join(multiGo, "go.mod"), "module example.com/root\n\ngo 1.26\n")
	writeFile(t, filepath.Join(multiGo, "ok_test.go"), "package root\nimport \"testing\"\nfunc TestRoot(t *testing.T) {}\n")
	writeFile(t, filepath.Join(multiGo, "child/go.mod"), "module example.com/child\n\ngo 1.26\n")
	writeFile(t, filepath.Join(multiGo, "child/child_test.go"), "package child\nimport \"testing\"\nfunc TestChild(t *testing.T) {}\n")
	multiOK := runCLI(t, multiGo, 0, []string{"run"}, withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...))
	requireContains(t, multiOK.Stdout, "verified: all @ tree ", "pure multi-module go allowed")
	if _, err := os.Stat(filepath.Join(multiGo, ".git", "dfs-impact-baseline.json")); !os.IsNotExist(err) {
		t.Fatalf("pure multi-module go stays full-only without baseline, stat err=%v", err)
	}
}

func TestAutoAdmissionPythonAndNodeZeroImpactConfig(t *testing.T) {
	t.Run("python-auto-and-subprocess-guard", func(t *testing.T) {
		repo := initRepo(t, filepath.Join(t.TempDir(), "auto-py"))
		stubDir := t.TempDir()
		modePath := filepath.Join(stubDir, "dfs-pytest-impact.mode")
		stubPath := writeE2EPytestStub(t, stubDir, modePath)
		writeFile(t, filepath.Join(repo, "pyproject.toml"), "[tool.pytest.ini_options]\ntestpaths = [\"tests\"]\n")
		writeFile(t, filepath.Join(repo, "src/app/__init__.py"), "")
		writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b\n")
		writeFile(t, filepath.Join(repo, "tests/test_math.py"), "from app.math import add\ndef test_add():\n    assert add(1, 2) == 3\n")
		writeFile(t, filepath.Join(repo, "tests/test_cli.py"), "import subprocess\ndef test_cli():\n    assert subprocess is not None\n")
		writeFile(t, filepath.Join(repo, "tests/test_a.py"), "def test_a():\n    assert True\n")
		writeFile(t, filepath.Join(repo, "tests/test_b.py"), "def test_b():\n    assert True\n")
		writeFile(t, filepath.Join(repo, ".dfs.toml"), fmt.Sprintf("[tests]\ncommand = [%q, \"-q\"]\n", filepath.ToSlash(stubPath)))
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "seed auto py")

		cold := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
		requireContains(t, cold.Stdout, "verified: all @ tree ", "cold auto python")
		if strings.Contains(cold.Stdout, "[NOTE]") {
			t.Fatalf("cold auto python must not emit [NOTE]:\n%s", cold.Stdout)
		}

		writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b + 0\n")
		imp := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
		// Selects test_math.py + subprocess suspect test_cli.py (2/4).
		requireContains(t, imp.Stdout, "verified: impact:2/4 @ tree ", "auto python includes subprocess test")
	})

	t.Run("node-vitest-auto-without-impact-table", func(t *testing.T) {
		repo := seedNodeE2ERepo(t, "vitest")
		// Remove [tests.impact] completely; keep only explicit command.
		writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = [\"node\", \"node_modules/vitest/vitest.js\", \"run\"]\n[tests.cache]\nenv_keys = []\n")
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "auto node vitest")

		opts := []cliOption{withUnset(unsetCIEnv()...), withEnv(map[string]string{"NODE_ENV": "test"})}
		cold := runCLI(t, repo, 0, []string{"run"}, opts...)
		requireContains(t, cold.Stdout, "verified: all @ tree ", "cold auto vitest")
		if strings.Contains(cold.Stdout, "[NOTE]") {
			t.Fatalf("cold auto vitest must not emit [NOTE]:\n%s", cold.Stdout)
		}

		writeFile(t, filepath.Join(repo, "src/a.ts"), "export const a = 2;\n")
		imp := runCLI(t, repo, 0, []string{"run"}, opts...)
		requireContains(t, imp.Stdout, "verified: impact:1/4 @ tree ", "auto vitest impact run")
	})
}
