package run

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func writePythonTargetedTOML(t *testing.T, root, stub, extra string) {
	t.Helper()
	body := fmt.Sprintf(`[tests]
command = [%q, "-q"]

[tests.impact]
enabled = true
adapter = "pytest"
max_affected_ratio = 0.7
%s
[tests.cache]
max_full_entries = 8
`, filepath.ToSlash(stub), extra)
	scopedWrite(t, root, ".dfs.toml", body)
}

func assertNoPytestTempReports(t *testing.T, gitDir string) {
	t.Helper()
	leftovers, _ := filepath.Glob(filepath.Join(gitDir, "dfs-pytest-report-*.xml"))
	if len(leftovers) != 0 {
		t.Fatalf("leftover ephemeral pytest XML reports: %v", leftovers)
	}
}

func TestTargetedPythonProofWriteThroughReusedByBareRun(t *testing.T) {
	clearScopedCIEnv(t)
	root, stub, _ := initPythonImpactStubRepo(t, nil)
	gd := impactGitDir(t, root)
	writePythonTargetedTOML(t, root, stub, "")
	runGitCmd(t, root, "add", ".dfs.toml")
	runGitCmd(t, root, "commit", "-qm", "add config")

	// 1. Cold full baseline.
	base := Run(Options{ExplicitCwd: root})
	if base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("baseline failed: %+v", base)
	}

	// 2. Edit math.py and text.py (2/4 testable files affected).
	scopedWrite(t, root, "src/app/math.py", "def add(a, b):\n    return a + b + 0\n")
	scopedWrite(t, root, "src/app/text.py", "def upper(s):\n    return s.upper() + ''\n")

	// 3. Targeted pytest file writes 1 unit proof without updating Stop receipt.
	t1 := Run(Options{ExplicitCwd: root, Target: strPtr("tests/sub/test_math.py")})
	if t1.ExitCode != 0 || t1.Kind != KindTargeted || t1.ProofSaved != 1 {
		t.Fatalf("targeted pytest = %+v, want ProofSaved=1", t1)
	}
	assertNoPytestTempReports(t, gd)
	rec := storage.Load(storage.StatePath(gd))
	if rec.TreeHash == t1.TreeHash {
		t.Fatalf("targeted pytest must not write Stop receipt: %+v", rec)
	}

	// 4. Bare run reuses tests/sub/test_math.py and executes only tests/test_text.py.
	bare := Run(Options{ExplicitCwd: root})
	if bare.ExitCode != 0 || bare.Kind != KindVerified || bare.Source != receipt.ProvenanceMixed {
		t.Fatalf("bare run = %+v, want mixed provenance", bare)
	}
	if bare.ImpactSummary == nil || bare.ImpactSummary.Ran != 1 || bare.ImpactSummary.Reused != 1 {
		t.Fatalf("unexpected bare summary: %+v", bare.ImpactSummary)
	}
}

func TestTargetedPythonProofAntiExamplesAndFailureInvalidation(t *testing.T) {
	clearScopedCIEnv(t)
	root, stub, modePath := initPythonImpactStubRepo(t, map[string]string{
		"tests/test_always.py": "def test_always(): assert True\n",
	})
	gd := impactGitDir(t, root)
	writePythonTargetedTOML(t, root, stub, "always_run = [\"tests/test_always.py\"]\n")
	runGitCmd(t, root, "add", ".dfs.toml", "tests/test_always.py")
	runGitCmd(t, root, "commit", "-qm", "add config")
	setMode := func(mode string) {
		t.Helper()
		if err := os.WriteFile(modePath, []byte(mode), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if base := Run(Options{ExplicitCwd: root}); base.ExitCode != 0 {
		t.Fatalf("baseline failed: %+v", base)
	}
	scopedWrite(t, root, "src/app/math.py", "def add(a, b):\n    return a + b + 0\n")

	// 1. --filter saves 0 proofs.
	if res := Run(Options{ExplicitCwd: root, Target: strPtr("tests/sub/test_math.py"), Filter: "test_add"}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("--filter must save 0 proofs: %+v", res)
	}

	// 2. always_run saves 0 proofs.
	if res := Run(Options{ExplicitCwd: root, Target: strPtr("tests/test_always.py")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("always_run must save 0 proofs: %+v", res)
	}

	// 3. skipped-only JUnit XML blocks (#104) and saves 0 proofs.
	setMode("skipped")
	skipRes := Run(Options{ExplicitCwd: root, Target: strPtr("tests/sub/test_math.py")})
	if skipRes.ExitCode != 0 || skipRes.ProofSaved != 0 {
		t.Fatalf("skipped-only must save 0 proofs (or block): %+v", skipRes)
	}
	assertNoPytestTempReports(t, gd)
	setMode("")

	// 4. LastFailedUnits prevents saving proof and is preserved.
	uc, ok := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if !ok {
		t.Fatal("missing unit cache")
	}
	uc.LastFailedUnits = []string{"tests/sub/test_math.py"}
	if err := storage.SaveUnitCache(storage.UnitCachePath(gd), uc); err != nil {
		t.Fatal(err)
	}
	resLF := Run(Options{ExplicitCwd: root, Target: strPtr("tests/sub/test_math.py")})
	if resLF.ExitCode != 0 || resLF.ProofSaved != 0 {
		t.Fatalf("LastFailedUnits must prevent proof save: %+v", resLF)
	}
	ucAfter, _ := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if len(ucAfter.LastFailedUnits) != 1 || ucAfter.LastFailedUnits[0] != "tests/sub/test_math.py" {
		t.Fatalf("targeted pass must preserve LastFailedUnits: %+v", ucAfter.LastFailedUnits)
	}

	// 5. dfs-scope-invalidated prevents saving proof and is preserved.
	if err := storage.MarkScopeBaselineInvalidated(gd); err != nil {
		t.Fatal(err)
	}
	resInv := Run(Options{ExplicitCwd: root, Target: strPtr("tests/sub/test_math.py")})
	if resInv.ExitCode != 0 || resInv.ProofSaved != 0 || !storage.ScopeBaselineInvalidated(gd) {
		t.Fatalf("invalidated scope must prevent proof save and stay set: %+v", resInv)
	}

	// Restore clean baseline.
	if base := Run(Options{ExplicitCwd: root}); base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("recovery failed: %+v", base)
	}
	scopedWrite(t, root, "src/app/math.py", "def add(a, b):\n    return a + b + 1\n")

	// 6. Corrupt dfs-unit-cache.json prevents saving proof and is untouched.
	if err := os.WriteFile(storage.UnitCachePath(gd), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	resCorrupt := Run(Options{ExplicitCwd: root, Target: strPtr("tests/sub/test_math.py")})
	if resCorrupt.ExitCode != 0 || resCorrupt.ProofSaved != 0 {
		t.Fatalf("corrupt cache must save 0 proofs: %+v", resCorrupt)
	}
	if raw, _ := os.ReadFile(storage.UnitCachePath(gd)); string(raw) != "{corrupt" {
		t.Fatalf("corrupt unit cache was overwritten: %q", string(raw))
	}

	// Restore clean baseline.
	if base := Run(Options{ExplicitCwd: root, Fresh: true}); base.ExitCode != 0 {
		t.Fatalf("fresh baseline failed: %+v", base)
	}
	scopedWrite(t, root, "src/app/math.py", "def add(a, b):\n    return a + b + 2\n")

	// 7. Mid-run tree edit blocks and saves 0 proofs.
	setMode("dirty")
	dirtyRes := Run(Options{ExplicitCwd: root, Target: strPtr("tests/sub/test_math.py")})
	setMode("")
	if dirtyRes.ExitCode == 0 || !strings.Contains(dirtyRes.Reason, "worktree changed") {
		t.Fatalf("mid-run edit must block: %+v", dirtyRes)
	}
	if ucDirty, ok := storage.LoadUnitCache(storage.UnitCachePath(gd)); ok {
		if _, exists := ucDirty.UnitProofs["tests/sub/test_math.py"]; exists {
			t.Fatalf("mid-run edit must save 0 proofs: %+v", ucDirty.UnitProofs)
		}
	}
	_ = os.Remove(filepath.Join(root, "midrun-dirty.txt"))

	// 8. Targeted failure invalidates cache (#103) and marks ScopeBaselineInvalidated.
	setMode("fail")
	failRes := Run(Options{ExplicitCwd: root, Target: strPtr("tests/sub/test_math.py")})
	setMode("")
	if failRes.ExitCode == 0 || !storage.ScopeBaselineInvalidated(gd) {
		t.Fatalf("targeted failure must block and mark invalidated: %+v", failRes)
	}
	ucFail, ok := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if !ok || len(ucFail.LastFailedUnits) == 0 || ucFail.LastFailedUnits[0] != "tests/sub/test_math.py" {
		t.Fatalf("expected LastFailedUnits=[tests/sub/test_math.py], got %+v", ucFail.LastFailedUnits)
	}
	assertNoPytestTempReports(t, gd)
}

func TestTargetedPythonProofAutoModeSuspectRejected(t *testing.T) {
	clearScopedCIEnv(t)
	root, stub, _ := initPythonImpactStubRepo(t, map[string]string{
		"tests/e2e/test_flow.py": "def test_flow(): assert True\n",
		"tests/test_subproc.py":  "import subprocess\ndef test_sub(): subprocess.run(['true'])\n",
	})
	stubDir := filepath.Dir(stub)
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// No .dfs.toml -> AutoMode.
	if base := Run(Options{ExplicitCwd: root}); base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("auto baseline failed: %+v", base)
	}
	scopedWrite(t, root, "src/app/math.py", "def add(a, b):\n    return a + b + 0\n")

	if res := Run(Options{ExplicitCwd: root, Target: strPtr("tests/e2e/test_flow.py")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("auto-mode e2e suspect must save 0 proofs: %+v", res)
	}
	if res := Run(Options{ExplicitCwd: root, Target: strPtr("tests/test_subproc.py")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("auto-mode subprocess suspect must save 0 proofs: %+v", res)
	}
	if res := Run(Options{ExplicitCwd: root, Target: strPtr("tests/sub/test_math.py")}); res.ExitCode != 0 || res.ProofSaved != 1 {
		t.Fatalf("auto-mode plain test should save 1 proof: %+v", res)
	}
}
