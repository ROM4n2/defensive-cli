package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func initPythonImpactStubRepo(t *testing.T, extraPy map[string]string) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	runGitCmd(t, root, "init", "-b", "main")
	runGitCmd(t, root, "config", "user.name", "Test")
	runGitCmd(t, root, "config", "user.email", "test@example.com")

	files := map[string]string{
		"pyproject.toml":         "[tool.pytest.ini_options]\ntestpaths = [\"tests\"]\n",
		"src/app/__init__.py":    "",
		"src/app/math.py":        "def add(a, b):\n    return a + b\n",
		"src/app/text.py":        "def upper(s):\n    return s.upper()\n",
		"tests/sub/conftest.py":  "VAL = 1\n",
		"tests/sub/test_math.py": "from app.math import add\ndef test_add():\n    assert add(1, 2) == 3\n",
		"tests/test_text.py":     "from app.text import upper\ndef test_u():\n    assert upper('a') == 'A'\n",
		"tests/test_a.py":        "def test_a():\n    assert True\n",
		"tests/test_b.py":        "def test_b():\n    assert True\n",
	}
	for k, v := range extraPy {
		files[k] = v
	}
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Deterministic cross-platform stub pytest runner written outside worktree.
	stubDir := t.TempDir()
	modePath := filepath.Join(stubDir, "dfs-pytest-impact.mode")
	logPath := filepath.Join(stubDir, "pytest.log")
	stubPath := writePytestStub(t, stubDir, modePath)
	t.Setenv("DFS_STUB_PYTEST_LOG", logPath)
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-m", "initial")
	return root, stubPath, modePath
}

func writePytestStub(t *testing.T, dir, modePath string) string {
	t.Helper()
	src := buildEngineStub(t)
	body, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	name := "pytest"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dst := filepath.Join(dir, name)
	if err := os.WriteFile(dst, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modePath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return dst
}

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed in %s: %v\n%s", args, dir, err, string(out))
	}
}

func TestRunPythonImpactLifecycleUnitProofAndFailures(t *testing.T) {
	clearScopedCIEnv(t)
	root, stub, modePath := initPythonImpactStubRepo(t, nil)
	setStubMode := func(mode string) {
		t.Helper()
		if err := os.WriteFile(modePath, []byte(mode), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Config{
		TestCommand: []string{stub, "-q"},
		Impact: config.ImpactConfig{
			Configured:       true,
			Enabled:          true,
			Adapter:          "pytest",
			MaxAffectedRatio: 0.6,
		},
		Cache: config.CacheConfig{Configured: true, MaxFullEntries: 8},
	}
	plan := testplan.Plan{Label: "all", Argv: []string{stub, "-q"}}
	gitDir, ok := git.Dir(root)
	if !ok {
		t.Fatal("missing git dir")
	}

	// 1. First full run creates pytest baseline.
	tree1, _ := git.WorktreeTreeHash(root)
	res1, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree1, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || res1.ExitCode != 0 || res1.Scope != "all" || res1.Source != receipt.ProvenanceExecuted {
		t.Fatalf("step 1 full run failed: handled=%v res=%+v", handled, res1)
	}
	base, baseOK := storage.LoadImpactBaseline(storage.ImpactBaselinePath(gitDir))
	if !baseOK || base.Adapter != "pytest" || base.TotalTestable != 4 {
		t.Fatalf("unexpected saved baseline: ok=%v notice=%q base=%+v", baseOK, res1.Notice, base)
	}

	// 2. Identical rerun hits full-tree LRU cache.
	resLRU, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree1, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resLRU.ExitCode != 0 || resLRU.Source != receipt.ProvenanceReused {
		t.Fatalf("step 2 LRU hit failed: handled=%v res=%+v", handled, resLRU)
	}

	// 3. Env change (PYTHONPATH) forces cache miss (#103).
	t.Setenv("PYTHONPATH", "alt_src")
	resEnv, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree1, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resEnv.ExitCode != 0 || resEnv.Source != receipt.ProvenanceExecuted {
		t.Fatalf("step 3 env miss failed: handled=%v res=%+v", handled, resEnv)
	}

	// 4. Editing src/app/math.py selects only tests/sub/test_math.py.
	mathPath := filepath.Join(root, "src", "app", "math.py")
	if err := os.WriteFile(mathPath, []byte("def add(a, b):\n    return a + b + 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree2, _ := git.WorktreeTreeHash(root)
	resImp, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree2, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resImp.ExitCode != 0 || resImp.Scope != "impact:1/4" || resImp.Source != receipt.ProvenanceExecuted || resImp.BaselineTree != tree1 {
		t.Fatalf("step 4 impact run failed: handled=%v res=%+v", handled, resImp)
	}
	// Verify ephemeral JUnit XML files were cleaned up.
	leftovers, _ := filepath.Glob(filepath.Join(gitDir, "dfs-pytest-report-*.xml"))
	if len(leftovers) != 0 {
		t.Fatalf("leftover temp report files: %v", leftovers)
	}

	// 5. Re-running with same tree2 and unchanged math unit reuses UnitProof!
	resProof, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree2, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resProof.ExitCode != 0 || resProof.Scope != "impact:1/4" || resProof.Source != receipt.ProvenanceReused {
		t.Fatalf("step 5 unit proof reuse failed: handled=%v res=%+v", handled, resProof)
	}

	// 6. Failure invalidates cache & records LastFailedUnits (#103).
	if err := os.WriteFile(mathPath, []byte("def add(a, b):\n    return a + b + 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree3, _ := git.WorktreeTreeHash(root)
	setStubMode("fail")
	resFail, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree3, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resFail.ExitCode != 1 {
		t.Fatalf("step 6 expected failure exit 1, got handled=%v res=%+v", handled, resFail)
	}
	cacheRec, _ := storage.LoadUnitCache(storage.UnitCachePath(gitDir))
	if len(cacheRec.LastFailedUnits) == 0 || cacheRec.LastFailedUnits[0] != "tests/sub/test_math.py" {
		t.Fatalf("expected LastFailedUnits to record tests/sub/test_math.py, got %+v", cacheRec.LastFailedUnits)
	}

	// 7. Missing JUnit XML blocks (#104).
	setStubMode("noxml")
	resNoXML, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree3, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resNoXML.ExitCode != 1 || !strings.Contains(resNoXML.Reason, "JUnit") {
		t.Fatalf("step 7 expected missing XML block, got handled=%v res=%+v", handled, resNoXML)
	}

	// 8. Exit 5 (NO_TESTS_COLLECTED) blocks (#104).
	setStubMode("exit5")
	resExit5, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree3, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resExit5.ExitCode != 1 {
		t.Fatalf("step 8 expected exit 5 block, got handled=%v res=%+v", handled, resExit5)
	}

	// 9. Skipped-only JUnit XML (0 passed) blocks (#104).
	setStubMode("skipped")
	resSkip, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree3, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resSkip.ExitCode != 1 || !strings.Contains(resSkip.Reason, "zero test") {
		t.Fatalf("step 9 expected skipped-only zero-test block, got handled=%v res=%+v", handled, resSkip)
	}

	// 10. Fresh run recovers cleanly and clears LastFailedUnits on full pass.
	setStubMode("")
	resFresh, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree3, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{Fresh: true})
	if !handled || resFresh.ExitCode != 0 || resFresh.Scope != "all" || !resFresh.ImpactFallback {
		t.Fatalf("step 10 expected fresh full run, got handled=%v res=%+v", handled, resFresh)
	}
	cacheAfterFresh, _ := storage.LoadUnitCache(storage.UnitCachePath(gitDir))
	if len(cacheAfterFresh.LastFailedUnits) != 0 {
		t.Fatalf("expected fresh full pass to clear LastFailedUnits, got %v", cacheAfterFresh.LastFailedUnits)
	}

	// 11. Dynamic import (importlib) forces full fallback with notice.
	if err := os.WriteFile(mathPath, []byte("import importlib\ndef add(a, b):\n    return a + b + 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree4, _ := git.WorktreeTreeHash(root)
	resDyn, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree4, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resDyn.ExitCode != 0 || resDyn.Scope != "all" || !strings.Contains(resDyn.Notice, "dynamic") {
		t.Fatalf("step 11 expected dynamic import fallback, got handled=%v res=%+v", handled, resDyn)
	}

	// 12. Syntax error forces full fallback with notice.
	if err := os.WriteFile(mathPath, []byte("def broken(:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree5, _ := git.WorktreeTreeHash(root)
	resSyn, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree5, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{})
	if !handled || resSyn.ExitCode != 0 || resSyn.Scope != "all" || !strings.Contains(resSyn.Notice, "syntax") {
		t.Fatalf("step 12 expected syntax fallback, got handled=%v res=%+v", handled, resSyn)
	}
}

func zeroTime() time.Time { return time.Time{} }
