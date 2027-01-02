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
	e2eParallel(t)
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
	e2eParallel(t)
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
	e2eParallel(t)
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
	writeFile(t, filepath.Join(nested, "web/package.json"), `{"name":"web","scripts":{"test":"vitest run"}}`)
	resNested := runCLI(t, nested, 1, []string{"run"})
	requireTwoLineBlock(t, resNested.Stderr)
	requireContains(t, resNested.Stderr, "web (node)", "lists nested manifest")

	// 3b. Runtime-only nested package.json (no scripts.test, no test deps/files)
	//     does NOT block Go bare run and still enables auto-impact.
	runtimeOnly := seedAutoGoRepo(t)
	writeFile(t, filepath.Join(runtimeOnly, "tools/runtime-adapters/package.json"), `{"name":"adapters","dependencies":{"lodash":"^4.17.21"}}`)
	runGit(t, runtimeOnly, "add", "-A")
	runGit(t, runtimeOnly, "commit", "-qm", "add runtime-only node adapter")
	resRuntimeCold := runCLI(t, runtimeOnly, 0, []string{"run"}, withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...), withTimeout(180*time.Second))
	requireContains(t, resRuntimeCold.Stdout, "verified: all @ tree ", "runtime-only node adapter allows Go auto baseline")
	if _, err := os.Stat(filepath.Join(runtimeOnly, ".git", "dfs-impact-baseline.json")); err != nil {
		t.Fatalf("expected auto impact baseline with runtime-only node adapter: %v", err)
	}

	// 4. Explicit [tests].command on mixed repo is NOT blocked.
	writeFile(t, filepath.Join(mixed, ".dfs.toml"), "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n")
	mixedOK := runCLI(t, mixed, 0, []string{"run"}, withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...))
	requireContains(t, mixedOK.Stdout, "verified: all @ tree ", "explicit command allowed on mixed repo")

	// 5. Pure multi-module Go without [tests].command is NOT blocked and auto-admits joint-graph impact.
	multiGo := initRepo(t, filepath.Join(t.TempDir(), "multi-go"))
	writeFile(t, filepath.Join(multiGo, "go.mod"), "module example.com/root\n\ngo 1.26\n")
	writeFile(t, filepath.Join(multiGo, "ok_test.go"), "package root\nimport \"testing\"\nfunc TestRoot(t *testing.T) {}\n")
	writeFile(t, filepath.Join(multiGo, "child/go.mod"), "module example.com/child\n\ngo 1.26\n")
	writeFile(t, filepath.Join(multiGo, "child/child_test.go"), "package child\nimport \"testing\"\nfunc TestChild(t *testing.T) {}\n")
	multiOK := runCLI(t, multiGo, 0, []string{"run"}, withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...))
	requireContains(t, multiOK.Stdout, "verified: all @ tree ", "pure multi-module go allowed")
	if _, err := os.Stat(filepath.Join(multiGo, ".git", "dfs-impact-baseline.json")); err != nil {
		t.Fatalf("pure multi-module go should write auto impact baseline: %v", err)
	}
}

func TestMultiModuleGoAutoImpactAndReplaceBoundaries(t *testing.T) {
	e2eParallel(t)
	opts := []cliOption{withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...), withTimeout(180 * time.Second)}

	t.Run("isolated-child-skips-root-e2e-suspect-and-signs-stop", func(t *testing.T) {
		repo := initRepo(t, filepath.Join(t.TempDir(), "multi-go-iso"))
		sentinel := filepath.Join(t.TempDir(), "root-e2e.ran")
		writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/root\n\ngo 1.26\n")
		writeFile(t, filepath.Join(repo, "shared/s.go"), "package shared\nfunc Msg() string { return \"v1\" }\n")
		writeFile(t, filepath.Join(repo, "shared/s_test.go"), "package shared\nimport \"testing\"\nfunc TestMsg(t *testing.T) { _ = Msg() }\n")
		writeFile(t, filepath.Join(repo, "tests/e2e/e2e_test.go"), `package e2e
import (
	"os"
	"os/exec"
	"testing"
)
func TestRootE2E(t *testing.T) {
	if p := os.Getenv("DFS_ROOT_SENTINEL"); p != "" {
		if err := os.WriteFile(p, []byte("ran"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatal(err)
	}
}
`)
		writeFile(t, filepath.Join(repo, "ui-app/go.mod"), "module example.com/uiapp\n\ngo 1.26\n")
		writeFile(t, filepath.Join(repo, "ui-app/view/v.go"), "package view\nfunc Title() string { return \"v1\" }\n")
		writeFile(t, filepath.Join(repo, "ui-app/view/v_test.go"), "package view\nimport \"testing\"\nfunc TestTitle(t *testing.T) { _ = Title() }\n")
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "seed isolated multi-module go")

		isoOpts := append(append([]cliOption(nil), opts...), withEnv(map[string]string{"DFS_ROOT_SENTINEL": sentinel}))
		cold := runCLI(t, repo, 0, []string{"run"}, isoOpts...)
		requireContains(t, cold.Stdout, "verified: all @ tree ", "cold multi-module baseline")
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("expected cold run to execute root e2e: %v", err)
		}
		_ = os.Remove(sentinel)

		writeFile(t, filepath.Join(repo, "ui-app/view/v.go"), "package view\nfunc Title() string { return \"v2\" }\n")
		imp := runCLI(t, repo, 0, []string{"run"}, isoOpts...)
		requireContains(t, imp.Stdout, "verified: impact:1/3 @ tree ", "isolated child edit runs only 1/3")
		if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
			t.Fatalf("root e2e must not run for isolated ui-app edit, stat err=%v", err)
		}
		runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, isoOpts...)

		// Nested go.mod change falls back to full suite.
		writeFile(t, filepath.Join(repo, "ui-app/go.mod"), "module example.com/uiapp\n\ngo 1.26\n\n// touch\n")
		modFull := runCLI(t, repo, 0, []string{"run"}, isoOpts...)
		requireContains(t, modFull.Stdout, "verified: all @ tree ", "nested go.mod change falls back full")
	})

	t.Run("in-repo-relative-replace-cross-module-graph", func(t *testing.T) {
		repo := initRepo(t, filepath.Join(t.TempDir(), "multi-go-replace"))
		writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/root\n\ngo 1.26\n")
		writeFile(t, filepath.Join(repo, "shared/s.go"), "package shared\nfunc Msg() string { return \"v1\" }\n")
		writeFile(t, filepath.Join(repo, "shared/s_test.go"), "package shared\nimport \"testing\"\nfunc TestMsg(t *testing.T) { _ = Msg() }\n")
		writeFile(t, filepath.Join(repo, "a/a.go"), "package a\nfunc A() int { return 1 }\n")
		writeFile(t, filepath.Join(repo, "a/a_test.go"), "package a\nimport \"testing\"\nfunc TestA(t *testing.T) { _ = A() }\n")
		writeFile(t, filepath.Join(repo, "b/b.go"), "package b\nfunc B() int { return 1 }\n")
		writeFile(t, filepath.Join(repo, "b/b_test.go"), "package b\nimport \"testing\"\nfunc TestB(t *testing.T) { _ = B() }\n")
		writeFile(t, filepath.Join(repo, "ui-app/go.mod"), "module example.com/uiapp\n\ngo 1.26\n\nrequire example.com/root v0.0.0\n\nreplace example.com/root => ..\n")
		writeFile(t, filepath.Join(repo, "ui-app/view/v.go"), "package view\nimport \"example.com/root/shared\"\nfunc Title() string { return shared.Msg() }\n")
		writeFile(t, filepath.Join(repo, "ui-app/view/v_test.go"), "package view\nimport \"testing\"\nfunc TestTitle(t *testing.T) { if Title() == \"\" { t.Fatal() } }\n")
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "seed in-repo replace multi-module go")

		cold := runCLI(t, repo, 0, []string{"run"}, opts...)
		requireContains(t, cold.Stdout, "verified: all @ tree ", "cold in-repo replace baseline")

		// Editing ui-app/view/v.go runs only ui-app/view (1/4).
		writeFile(t, filepath.Join(repo, "ui-app/view/v.go"), "package view\nimport \"example.com/root/shared\"\nfunc Title() string { return shared.Msg() + \"!\" }\n")
		uiImp := runCLI(t, repo, 0, []string{"run"}, opts...)
		requireContains(t, uiImp.Stdout, "verified: impact:1/4 @ tree ", "in-repo replace child-only edit")

		// Restore child and edit root/shared/s.go -> selects BOTH root/shared AND ui-app/view (2/4).
		runGit(t, repo, "checkout", "--", "ui-app/view/v.go")
		writeFile(t, filepath.Join(repo, "shared/s.go"), "package shared\nfunc Msg() string { return \"v2\" }\n")
		crossImp := runCLI(t, repo, 0, []string{"run"}, opts...)
		requireContains(t, crossImp.Stdout, "verified: impact:2/4 @ tree ", "in-repo replace cross-module reverse dep")
	})

	t.Run("external-replace-and-gowork-fallback-full", func(t *testing.T) {
		parent := t.TempDir()
		ext := filepath.Join(parent, "extmod")
		writeFile(t, filepath.Join(ext, "go.mod"), "module example.com/ext\n\ngo 1.26\n")
		writeFile(t, filepath.Join(ext, "e.go"), "package ext\nfunc Val() int { return 1 }\n")

		repo := initRepo(t, filepath.Join(parent, "repo"))
		writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/root\n\ngo 1.26\n")
		writeFile(t, filepath.Join(repo, "a/a.go"), "package a\nfunc A() int { return 1 }\n")
		writeFile(t, filepath.Join(repo, "a/a_test.go"), "package a\nimport \"testing\"\nfunc TestA(t *testing.T) { _ = A() }\n")
		writeFile(t, filepath.Join(repo, "b/b.go"), "package b\nfunc B() int { return 1 }\n")
		writeFile(t, filepath.Join(repo, "b/b_test.go"), "package b\nimport \"testing\"\nfunc TestB(t *testing.T) { _ = B() }\n")
		writeFile(t, filepath.Join(repo, "child/go.mod"), "module example.com/child\n\ngo 1.26\n\nrequire example.com/ext v0.0.0\n\nreplace example.com/ext => ../../extmod\n")
		writeFile(t, filepath.Join(repo, "child/c.go"), "package child\nimport \"example.com/ext\"\nfunc C() int { return ext.Val() }\n")
		writeFile(t, filepath.Join(repo, "child/c_test.go"), "package child\nimport \"testing\"\nfunc TestC(t *testing.T) { _ = C() }\n")
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "seed external replace")

		cold := runCLI(t, repo, 0, []string{"run"}, opts...)
		requireContains(t, cold.Stdout, "verified: all @ tree ", "cold external replace")
		writeFile(t, filepath.Join(repo, "child/c.go"), "package child\nimport \"example.com/ext\"\nfunc C() int { return ext.Val() + 1 }\n")
		extRun := runCLI(t, repo, 0, []string{"run"}, opts...)
		requireContains(t, extRun.Stdout, "verified: all @ tree ", "external replace falls back full")
	})
}

func TestMultiModuleGoExplicitScopesIssuesStopReceipt(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "multi-go-scopes"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/root\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, "root_test.go"), "package root\nimport \"os\"\nimport \"testing\"\nfunc TestRoot(t *testing.T) { if os.Getenv(\"DFS_FORBID_ROOT\") == \"1\" { t.Fatal(\"root must not run\") } }\n")
	writeFile(t, filepath.Join(repo, "ui-app/go.mod"), "module example.com/uiapp\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, "ui-app/view.go"), "package uiapp\nfunc Title() string { return \"v1\" }\n")
	writeFile(t, filepath.Join(repo, "ui-app/view_test.go"), "package uiapp\nimport \"testing\"\nfunc TestTitle(t *testing.T) { _ = Title() }\n")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), strings.Join([]string{
		"[tests]",
		`command = ["go", "test", "./..."]`,
		"",
		"[tests.scopes]",
		"[[tests.scopes.rules]]",
		`name = "ui-app"`,
		`paths = ["ui-app/**"]`,
		`command = ["go", "-C", "ui-app", "test", "./..."]`,
		"",
	}, "\n"))
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed multi-module go scopes")

	opts := []cliOption{withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...), withTimeout(180 * time.Second)}
	base := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, base.Stdout, "verified: all @ tree ", "baseline full pass")

	// Edit only ui-app/view.go and forbid root test execution.
	writeFile(t, filepath.Join(repo, "ui-app/view.go"), "package uiapp\nfunc Title() string { return \"v2\" }\n")
	scopedOpts := append(append([]cliOption(nil), opts...), withEnv(map[string]string{"DFS_FORBID_ROOT": "1"}))
	scoped := runCLI(t, repo, 0, []string{"run"}, scopedOpts...)
	requireContains(t, scoped.Stdout, "verified: scoped:ui-app @ tree ", "scoped ui-app receipt")

	// Stop gate must pass on the scoped receipt.
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, opts...)
}

func TestAutoAdmissionPythonAndNodeZeroImpactConfig(t *testing.T) {
	e2eParallel(t)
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
