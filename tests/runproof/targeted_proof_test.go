package runproof

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/run"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestTargetedProofWriteThroughReusedByBareRunAndRepeatedFresh(t *testing.T) {
	clearScopedCIEnv(t)
	counter := filepath.Join(t.TempDir(), "counts.txt")
	t.Setenv("DFS_COUNT_FILE", counter)
	t.Setenv("MY_TEST_SWITCH", "")

	repo := initTargetedProofRepo(t, nil, targetedReviewedTOML)
	gd := impactGitDir(t, repo)

	// 1. Cold baseline (executes a=1, b=1).
	base := run.Run(run.Options{ExplicitCwd: repo})
	if base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("baseline = %+v", base)
	}
	if err := os.Remove(counter); err != nil {
		t.Fatal(err)
	}

	// 2. Edit pkg/a and pkg/b (2/6 testable packages affected).
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit a\nfunc Val() int { return dep.Base() + 1 }\n")
	scopedWrite(t, repo, "pkg/b/b.go", "package b\nimport \"example.com/tp/pkg/dep\"\n// edit b\nfunc Val() int { return dep.Base() + 2 }\n")

	// 3. Targeted run ./pkg/a writes UnitProof, does NOT update Stop receipt.
	t1 := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if t1.ExitCode != 0 || t1.Kind != run.KindTargeted || t1.ProofSaved != 1 {
		t.Fatalf("targeted 1 = %+v", t1)
	}
	rec := storage.Load(storage.StatePath(gd))
	if rec.TreeHash == t1.TreeHash {
		t.Fatalf("targeted run must not update Stop receipt: %+v", rec)
	}
	if gotA := countLinesIn(t, counter, "a"); gotA != 1 {
		t.Fatalf("after t1, pkg/a count = %d, want 1", gotA)
	}

	// 4. Repeat same target ./pkg/a -> MUST execute fresh again (write-through, not read-through).
	t2 := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if t2.ExitCode != 0 || t2.Kind != run.KindTargeted || t2.ProofSaved != 1 {
		t.Fatalf("targeted 2 = %+v", t2)
	}
	if gotA := countLinesIn(t, counter, "a"); gotA != 2 {
		t.Fatalf("repeated targeted run must execute fresh: pkg/a count = %d, want 2", gotA)
	}

	// 5. Bare run reuses pkg/a proof and executes only pkg/b (mixed: ran=1, reused=1).
	bare := run.Run(run.Options{ExplicitCwd: repo})
	if bare.ExitCode != 0 || bare.Kind != run.KindVerified || bare.Source != receipt.ProvenanceMixed {
		t.Fatalf("bare run = %+v", bare)
	}
	if bare.ImpactSummary == nil || bare.ImpactSummary.Ran != 1 || bare.ImpactSummary.Reused != 1 {
		t.Fatalf("unexpected bare summary: %+v", bare.ImpactSummary)
	}
	if gotA, gotB := countLinesIn(t, counter, "a"), countLinesIn(t, counter, "b"); gotA != 2 || gotB != 1 {
		t.Fatalf("execution counts after bare run: a=%d (want 2), b=%d (want 1)", gotA, gotB)
	}
}

func TestTargetedProofRecursiveTargetSkipsNoTestPackages(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	repo := initTargetedProofRepo(t, map[string]string{
		"pkg/sub/a/a.go":      "package a\nfunc V() int { return 1 }\n",
		"pkg/sub/a/a_test.go": "package a\nimport \"testing\"\nfunc TestSubA(t *testing.T) {}\n",
		"pkg/sub/notest/n.go": "package notest\nfunc N() int { return 0 }\n",
	}, targetedReviewedTOML)

	base := run.Run(run.Options{ExplicitCwd: repo})
	if base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("baseline = %+v", base)
	}
	scopedWrite(t, repo, "pkg/sub/a/a.go", "package a\n// edit\nfunc V() int { return 1 }\n")
	rec := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/sub/...")})
	if rec.ExitCode != 0 || rec.Kind != run.KindTargeted || rec.ProofSaved != 1 {
		t.Fatalf("recursive targeted run = %+v, want ProofSaved=1", rec)
	}
	bare := run.Run(run.Options{ExplicitCwd: repo})
	if bare.ExitCode != 0 || bare.Kind != run.KindReused || bare.Source != receipt.ProvenanceReused {
		t.Fatalf("expected bare run to reuse recursive proof, got %+v", bare)
	}
}

func TestTargetedProofAntiExamplesDoNotSaveOrReuse(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")

	// 1. --filter and .go file target never save UnitProof.
	repo := initTargetedProofRepo(t, nil, targetedReviewedTOML)
	gd := impactGitDir(t, repo)
	if base := run.Run(run.Options{ExplicitCwd: repo}); base.ExitCode != 0 {
		t.Fatalf("baseline failed: %+v", base)
	}
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit\nfunc Val() int { return dep.Base() + 1 }\n")

	filtered := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a"), Filter: "TestA"})
	if filtered.ExitCode != 0 || filtered.ProofSaved != 0 {
		t.Fatalf("filtered run must not save proof: %+v", filtered)
	}
	fileTarget := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a/a_test.go")})
	if fileTarget.ExitCode != 0 || fileTarget.ProofSaved != 0 {
		t.Fatalf("file target must not save proof: %+v", fileTarget)
	}

	// 2. ScopeBaselineInvalidated prevents proof saving and is NOT cleared by targeted pass.
	if err := storage.MarkScopeBaselineInvalidated(gd); err != nil {
		t.Fatal(err)
	}
	duringInvalid := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if duringInvalid.ExitCode != 0 || duringInvalid.ProofSaved != 0 {
		t.Fatalf("invalidated baseline must block proof save: %+v", duringInvalid)
	}
	if !storage.ScopeBaselineInvalidated(gd) {
		t.Fatal("targeted pass must not clear ScopeBaselineInvalidated")
	}
	// Restore clean baseline.
	if base := run.Run(run.Options{ExplicitCwd: repo}); base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("recovery failed: %+v", base)
	}

	// 3. LastFailedUnits blocks saving proof for that unit and is NOT cleared.
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit 2\nfunc Val() int { return dep.Base() + 1 }\n")
	uc, ok := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if !ok {
		t.Fatal("expected unit cache")
	}
	uc.LastFailedUnits = []string{"example.com/tp/pkg/a"}
	if err := storage.SaveUnitCache(storage.UnitCachePath(gd), uc); err != nil {
		t.Fatal(err)
	}
	resLF := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if resLF.ExitCode != 0 || resLF.ProofSaved != 0 {
		t.Fatalf("LastFailedUnits must prevent saving proof: %+v", resLF)
	}
	ucAfter, ok := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if !ok || len(ucAfter.LastFailedUnits) != 1 || ucAfter.LastFailedUnits[0] != "example.com/tp/pkg/a" {
		t.Fatalf("targeted pass must preserve LastFailedUnits: %+v", ucAfter.LastFailedUnits)
	}

	// 4. Corrupt dfs-unit-cache.json prevents overwriting/saving proof.
	if err := os.WriteFile(storage.UnitCachePath(gd), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	resCorrupt := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if resCorrupt.ExitCode != 0 || resCorrupt.ProofSaved != 0 {
		t.Fatalf("corrupt cache must prevent saving proof: %+v", resCorrupt)
	}
	raw, _ := os.ReadFile(storage.UnitCachePath(gd))
	if string(raw) != "{corrupt" {
		t.Fatalf("targeted pass must not overwrite corrupt unit cache: %q", string(raw))
	}

	// 5. Dependency change invalidates saved UnitProof on next bare run.
	if base := run.Run(run.Options{ExplicitCwd: repo, Fresh: true}); base.ExitCode != 0 {
		t.Fatalf("fresh baseline failed: %+v", base)
	}
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit 3\nfunc Val() int { return dep.Base() + 1 }\n")
	if saved := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")}); saved.ExitCode != 0 || saved.ProofSaved != 1 {
		t.Fatalf("expected proof saved: %+v", saved)
	}
	// Mutate dependency code; bare run must re-execute pkg/a (and pkg/b, pkg/dep).
	scopedWrite(t, repo, "pkg/dep/dep.go", "package dep\n// dep change\nfunc Base() int { return 10 }\n")
	afterDep := run.Run(run.Options{ExplicitCwd: repo})
	if afterDep.ExitCode != 0 || afterDep.Source != receipt.ProvenanceExecuted {
		t.Fatalf("dep edit must miss saved proof and re-execute: %+v", afterDep)
	}
	if afterDep.ImpactSummary != nil && afterDep.ImpactSummary.Reused != 0 {
		t.Fatalf("dep edit must not reuse stale pkg/a proof: %+v", afterDep.ImpactSummary)
	}

	// 6. Targeted failure invalidates baseline & marks ScopeBaselineInvalidated.
	t.Setenv("MY_TEST_SWITCH", "fail")
	failRes := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if failRes.ExitCode == 0 || failRes.Kind != run.KindBlocked {
		t.Fatalf("expected targeted failure: %+v", failRes)
	}
	if !storage.ScopeBaselineInvalidated(gd) {
		t.Fatal("targeted failure must mark ScopeBaselineInvalidated")
	}
	if _, err := os.Lstat(storage.ImpactBaselinePath(gd)); !os.IsNotExist(err) {
		t.Fatalf("targeted failure must remove impact baseline: %v", err)
	}
}

func TestTargetedProofPolicyRejectionsAndAutoSuspect(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")

	// Auto mode: os/exec test package is auto-suspect -> must not save proof.
	repo := initTargetedProofRepo(t, map[string]string{
		"pkg/execpkg/exec.go": "package execpkg\nfunc V() int { return 1 }\n",
		"pkg/execpkg/exec_test.go": `package execpkg
import (
	"os/exec"
	"testing"
)
func TestExec(t *testing.T) { _ = exec.ErrNotFound }
`,
		"pkg/e2e/e2e.go":      "package e2e\nfunc V() int { return 1 }\n",
		"pkg/e2e/e2e_test.go": "package e2e\nimport \"testing\"\nfunc TestE2E(t *testing.T) {}\n",
	}, "") // no .dfs.toml -> auto mode

	if base := run.Run(run.Options{ExplicitCwd: repo}); base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("auto baseline = %+v", base)
	}
	scopedWrite(t, repo, "pkg/execpkg/exec.go", "package execpkg\n// edit\nfunc V() int { return 1 }\n")
	scopedWrite(t, repo, "pkg/e2e/e2e.go", "package e2e\n// edit\nfunc V() int { return 1 }\n")
	if res := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/execpkg")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("auto-suspect os/exec must not save proof: %+v", res)
	}
	if res := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/e2e")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("auto-suspect e2e must not save proof: %+v", res)
	}
	// Plain pkg/a in auto mode DOES save proof.
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit\nfunc Val() int { return dep.Base() + 1 }\n")
	if res := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")}); res.ExitCode != 0 || res.ProofSaved != 1 {
		t.Fatalf("plain auto-mode pkg/a should save proof: %+v", res)
	}
	// CI env prevents saving proof.
	t.Setenv("CI", "1")
	if res := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/b")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("CI env must not save proof: %+v", res)
	}
	t.Setenv("CI", "")

	// Pre-canceled context saves no proof.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if res := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/b"), Context: ctx}); res.ExitCode == 0 {
		t.Fatalf("canceled targeted run must fail: %+v", res)
	}
}
