package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func initTargetedProofRepo(t *testing.T, extraFiles map[string]string, tomlBody string) string {
	t.Helper()
	repo := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+cfg)
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Targeted Proof Test")
	runGit("config", "user.email", "tp@example.invalid")
	runGit("config", "commit.gpgsign", "false")

	files := map[string]string{
		"go.mod": "module example.com/tp\n\ngo 1.24.0\n",
		"pkg/dep/dep.go": "package dep\nfunc Base() int { return 10 }\n",
		"pkg/dep/dep_test.go": `package dep
import (
	"testing"
	_ "example.com/tp/pkg/extra"
)
func TestDep(t *testing.T) {
	if Base() != 10 { t.Fatal("bad") }
}
`,
		"pkg/extra/extra.go":      "package extra\nfunc Zero() int { return 0 }\n",
		"pkg/extra/extra_test.go": "package extra\nimport \"testing\"\nfunc TestExtra(t *testing.T) {}\n",
		"pkg/a/a.go":              "package a\nimport \"example.com/tp/pkg/dep\"\nfunc Val() int { return dep.Base() + 1 }\n",
		"pkg/a/a_test.go": `package a
import (
	"os"
	"testing"
)
func TestA(t *testing.T) {
	if p := os.Getenv("DFS_COUNT_FILE"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("a\n")
			_ = f.Close()
		}
	}
	if os.Getenv("MY_TEST_SWITCH") == "fail" {
		t.Fatal("forced failure")
	}
	if Val() != 11 { t.Fatal("bad") }
}
`,
		"pkg/b/b.go": "package b\nimport \"example.com/tp/pkg/dep\"\nfunc Val() int { return dep.Base() + 2 }\n",
		"pkg/b/b_test.go": `package b
import (
	"os"
	"testing"
)
func TestB(t *testing.T) {
	if p := os.Getenv("DFS_COUNT_FILE"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("b\n")
			_ = f.Close()
		}
	}
	if Val() != 12 { t.Fatal("bad") }
}
`,
		"pkg/c/c.go":      "package c\nfunc Val() int { return 3 }\n",
		"pkg/c/c_test.go": "package c\nimport \"testing\"\nfunc TestC(t *testing.T) {}\n",
		"pkg/d/d.go":      "package d\nfunc Val() int { return 4 }\n",
		"pkg/d/d_test.go": "package d\nimport \"testing\"\nfunc TestD(t *testing.T) {}\n",
	}
	if tomlBody != "" {
		files[".dfs.toml"] = tomlBody
	}
	for k, v := range extraFiles {
		files[k] = v
	}
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", "-A")
	runGit("commit", "-qm", "seed targeted proof repo")
	return repo
}

func countLinesIn(t *testing.T, path, target string) int {
	t.Helper()
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == target {
			n++
		}
	}
	return n
}

func strPtr(s string) *string { return &s }

const targetedReviewedTOML = `
[tests]
command = ["go", "test", "./..."]

[tests.impact]
enabled = true
max_affected_ratio = 0.7

[tests.cache]
env_keys = ["MY_TEST_SWITCH", "DFS_COUNT_FILE"]
max_full_entries = 4
`

func TestTargetedUnitHashParitySinglePkgVsFullRepo(t *testing.T) {
	// Include a dependency whose *_test.go imports pkg/extra AND an xtest cycle
	// (pkg/cyc_test -> pkg/help -> pkg/cyc) so single-pkg probe exercises ForTest backfill.
	repo := initTargetedProofRepo(t, map[string]string{
		"pkg/cyc/cyc.go": "package cyc\nfunc V() int { return 1 }\n",
		"pkg/cyc/cyc_test.go": `package cyc_test
import (
	"testing"
	"example.com/tp/pkg/help"
)
func TestCyc(t *testing.T) { if help.H() != 1 { t.Fatal("bad") } }
`,
		"pkg/help/help.go": "package help\nimport \"example.com/tp/pkg/cyc\"\nfunc H() int { return cyc.V() }\n",
	}, targetedReviewedTOML)

	tree, ok := git.WorktreeTreeHashForRoot(repo)
	if !ok {
		t.Fatal("cannot compute tree hash")
	}
	blobs, ok := git.TreeBlobHashes(repo, tree)
	if !ok {
		t.Fatal("cannot read blobs")
	}

	fullPkgs, reason, canceled := probeImpactPackagesForModulesCtx(context.Background(), repo, []string{""})
	if canceled || reason != "" {
		t.Fatalf("full probe failed: canceled=%v reason=%s", canceled, reason)
	}
	fullSnap, snapReason, snapOK := testplan.BuildGoGraphSnapshot(repo, fullPkgs)
	if !snapOK {
		t.Fatalf("full snapshot failed: %s", snapReason)
	}

	for _, tc := range []struct {
		pattern string
		unitID  string
	}{
		{pattern: "./pkg/a", unitID: "example.com/tp/pkg/a"},
		{pattern: "./pkg/cyc", unitID: "example.com/tp/pkg/cyc"},
	} {
		t.Run(tc.unitID, func(t *testing.T) {
			singlePkgs, reason, canceled := probeImpactPackagesForPatternCtx(context.Background(), repo, "", tc.pattern)
			if canceled || reason != "" {
				t.Fatalf("single probe failed: canceled=%v reason=%s", canceled, reason)
			}
			singleSnap, snapReason, snapOK := testplan.BuildGoGraphSnapshot(repo, singlePkgs)
			if !snapOK {
				t.Fatalf("single snapshot failed: %s", snapReason)
			}
			unit := testplan.SelectedUnit{ID: tc.unitID, Argv: testplan.GoUnitArgv(tc.unitID, "")}
			hFull := impactUnitHash(unit, tree, fullSnap, blobs)
			hSingle := impactUnitHash(unit, tree, singleSnap, blobs)
			if hFull == "" || hFull != hSingle {
				t.Fatalf("unit hash mismatch for %s:\nfull=%s\nsingle=%s", tc.unitID, hFull, hSingle)
			}
		})
	}
}

func TestTargetedProofWriteThroughReusedByBareRunAndRepeatedFresh(t *testing.T) {
	clearScopedCIEnv(t)
	counter := filepath.Join(t.TempDir(), "counts.txt")
	t.Setenv("DFS_COUNT_FILE", counter)
	t.Setenv("MY_TEST_SWITCH", "")

	repo := initTargetedProofRepo(t, nil, targetedReviewedTOML)
	gd := impactGitDir(t, repo)

	// 1. Cold baseline (executes a=1, b=1).
	base := Run(Options{ExplicitCwd: repo})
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
	t1 := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if t1.ExitCode != 0 || t1.Kind != KindTargeted || t1.ProofSaved != 1 {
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
	t2 := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if t2.ExitCode != 0 || t2.Kind != KindTargeted || t2.ProofSaved != 1 {
		t.Fatalf("targeted 2 = %+v", t2)
	}
	if gotA := countLinesIn(t, counter, "a"); gotA != 2 {
		t.Fatalf("repeated targeted run must execute fresh: pkg/a count = %d, want 2", gotA)
	}

	// 5. Bare run reuses pkg/a proof and executes only pkg/b (mixed: ran=1, reused=1).
	bare := Run(Options{ExplicitCwd: repo})
	if bare.ExitCode != 0 || bare.Kind != KindVerified || bare.Source != receipt.ProvenanceMixed {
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

	base := Run(Options{ExplicitCwd: repo})
	if base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("baseline = %+v", base)
	}
	scopedWrite(t, repo, "pkg/sub/a/a.go", "package a\n// edit\nfunc V() int { return 1 }\n")
	rec := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/sub/...")})
	if rec.ExitCode != 0 || rec.Kind != KindTargeted || rec.ProofSaved != 1 {
		t.Fatalf("recursive targeted run = %+v, want ProofSaved=1", rec)
	}
	bare := Run(Options{ExplicitCwd: repo})
	if bare.ExitCode != 0 || bare.Kind != KindReused || bare.Source != receipt.ProvenanceReused {
		t.Fatalf("expected bare run to reuse recursive proof, got %+v", bare)
	}
}

func TestTargetedProofAntiExamplesDoNotSaveOrReuse(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")

	// 1. --filter and .go file target never save UnitProof.
	repo := initTargetedProofRepo(t, nil, targetedReviewedTOML)
	gd := impactGitDir(t, repo)
	if base := Run(Options{ExplicitCwd: repo}); base.ExitCode != 0 {
		t.Fatalf("baseline failed: %+v", base)
	}
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit\nfunc Val() int { return dep.Base() + 1 }\n")

	filtered := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a"), Filter: "TestA"})
	if filtered.ExitCode != 0 || filtered.ProofSaved != 0 {
		t.Fatalf("filtered run must not save proof: %+v", filtered)
	}
	fileTarget := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a/a_test.go")})
	if fileTarget.ExitCode != 0 || fileTarget.ProofSaved != 0 {
		t.Fatalf("file target must not save proof: %+v", fileTarget)
	}

	// 2. ScopeBaselineInvalidated prevents proof saving and is NOT cleared by targeted pass.
	if err := storage.MarkScopeBaselineInvalidated(gd); err != nil {
		t.Fatal(err)
	}
	duringInvalid := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if duringInvalid.ExitCode != 0 || duringInvalid.ProofSaved != 0 {
		t.Fatalf("invalidated baseline must block proof save: %+v", duringInvalid)
	}
	if !storage.ScopeBaselineInvalidated(gd) {
		t.Fatal("targeted pass must not clear ScopeBaselineInvalidated")
	}
	// Restore clean baseline.
	if base := Run(Options{ExplicitCwd: repo}); base.ExitCode != 0 || base.Scope != "all" {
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
	resLF := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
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
	resCorrupt := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if resCorrupt.ExitCode != 0 || resCorrupt.ProofSaved != 0 {
		t.Fatalf("corrupt cache must prevent saving proof: %+v", resCorrupt)
	}
	raw, _ := os.ReadFile(storage.UnitCachePath(gd))
	if string(raw) != "{corrupt" {
		t.Fatalf("targeted pass must not overwrite corrupt unit cache: %q", string(raw))
	}

	// 5. Dependency change invalidates saved UnitProof on next bare run.
	if base := Run(Options{ExplicitCwd: repo, Fresh: true}); base.ExitCode != 0 {
		t.Fatalf("fresh baseline failed: %+v", base)
	}
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit 3\nfunc Val() int { return dep.Base() + 1 }\n")
	if saved := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")}); saved.ExitCode != 0 || saved.ProofSaved != 1 {
		t.Fatalf("expected proof saved: %+v", saved)
	}
	// Mutate dependency code; bare run must re-execute pkg/a (and pkg/b, pkg/dep).
	scopedWrite(t, repo, "pkg/dep/dep.go", "package dep\n// dep change\nfunc Base() int { return 10 }\n")
	afterDep := Run(Options{ExplicitCwd: repo})
	if afterDep.ExitCode != 0 || afterDep.Source != receipt.ProvenanceExecuted {
		t.Fatalf("dep edit must miss saved proof and re-execute: %+v", afterDep)
	}
	if afterDep.ImpactSummary != nil && afterDep.ImpactSummary.Reused != 0 {
		t.Fatalf("dep edit must not reuse stale pkg/a proof: %+v", afterDep.ImpactSummary)
	}

	// 6. Targeted failure invalidates baseline & marks ScopeBaselineInvalidated.
	t.Setenv("MY_TEST_SWITCH", "fail")
	failRes := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if failRes.ExitCode == 0 || failRes.Kind != KindBlocked {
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

	if base := Run(Options{ExplicitCwd: repo}); base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("auto baseline = %+v", base)
	}
	scopedWrite(t, repo, "pkg/execpkg/exec.go", "package execpkg\n// edit\nfunc V() int { return 1 }\n")
	scopedWrite(t, repo, "pkg/e2e/e2e.go", "package e2e\n// edit\nfunc V() int { return 1 }\n")
	if res := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/execpkg")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("auto-suspect os/exec must not save proof: %+v", res)
	}
	if res := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/e2e")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("auto-suspect e2e must not save proof: %+v", res)
	}
	// Plain pkg/a in auto mode DOES save proof.
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit\nfunc Val() int { return dep.Base() + 1 }\n")
	if res := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")}); res.ExitCode != 0 || res.ProofSaved != 1 {
		t.Fatalf("plain auto-mode pkg/a should save proof: %+v", res)
	}
	// CI env prevents saving proof.
	t.Setenv("CI", "1")
	if res := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/b")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("CI env must not save proof: %+v", res)
	}
	t.Setenv("CI", "")

	// Pre-canceled context saves no proof.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if res := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/b"), Context: ctx}); res.ExitCode == 0 {
		t.Fatalf("canceled targeted run must fail: %+v", res)
	}
}

func TestTargetedProofMultiModuleGo(t *testing.T) {
	clearScopedCIEnv(t)
	counter := filepath.Join(t.TempDir(), "mm-counts.txt")
	t.Setenv("DFS_COUNT_FILE", counter)
	t.Setenv("MY_TEST_SWITCH", "")

	repo := initTargetedProofRepo(t, map[string]string{
		"sub/go.mod": "module example.com/tp/sub\n\ngo 1.24.0\n",
		"sub/worker/w.go": "package worker\nfunc W() int { return 7 }\n",
		"sub/worker/w_test.go": `package worker
import (
	"os"
	"testing"
)
func TestWorker(t *testing.T) {
	if p := os.Getenv("DFS_COUNT_FILE"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("sub\n")
			_ = f.Close()
		}
	}
	if W() != 7 { t.Fatal("bad") }
}
`,
	}, "") // pure multi-module Go auto-admits!

	base := Run(Options{ExplicitCwd: repo})
	if base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("multi-module baseline = %+v", base)
	}
	_ = os.Remove(counter)

	scopedWrite(t, repo, "sub/worker/w.go", "package worker\n// edit\nfunc W() int { return 7 }\n")
	t1 := Run(Options{ExplicitCwd: repo, Target: strPtr("./sub/worker")})
	if t1.ExitCode != 0 || t1.Kind != KindTargeted || t1.ProofSaved != 1 {
		t.Fatalf("multi-module targeted run = %+v", t1)
	}
	if countLinesIn(t, counter, "sub") != 1 {
		t.Fatalf("expected sub count=1 after targeted run")
	}

	bare := Run(Options{ExplicitCwd: repo})
	if bare.ExitCode != 0 || bare.Kind != KindReused || bare.Source != receipt.ProvenanceReused {
		t.Fatalf("expected multi-module bare run to reuse proof, got %+v", bare)
	}
	if countLinesIn(t, counter, "sub") != 1 {
		t.Fatalf("expected sub count still 1 after reused bare run")
	}
}

func TestTargetedProofRetryFailureRetiresProof(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	repo := initTargetedProofRepo(t, nil, targetedReviewedTOML)
	gd := impactGitDir(t, repo)

	if base := Run(Options{ExplicitCwd: repo}); base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("baseline = %+v", base)
	}
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// retry edit\nfunc Val() int { return dep.Base() + 1 }\n")
	tPass := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if tPass.ExitCode != 0 || tPass.ProofSaved != 1 {
		t.Fatalf("expected initial targeted pass with proof saved, got %+v", tPass)
	}

	// Flip switch to fail and repeat same targeted pkg: must execute fresh, fail, and retire proof + baseline.
	t.Setenv("MY_TEST_SWITCH", "fail")
	tFail := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if tFail.ExitCode == 0 || tFail.Kind != KindBlocked {
		t.Fatalf("expected retry targeted failure, got %+v", tFail)
	}
	if !storage.ScopeBaselineInvalidated(gd) {
		t.Fatal("retry failure must mark ScopeBaselineInvalidated")
	}
	if uc, ok := storage.LoadUnitCache(storage.UnitCachePath(gd)); ok && len(uc.UnitProofs) != 0 {
		t.Fatalf("retry failure must retire UnitProofs: %+v", uc.UnitProofs)
	}
	// Bare run MUST re-run and fail (never reuse retired proof).
	bare := Run(Options{ExplicitCwd: repo})
	if bare.ExitCode == 0 || bare.Kind != KindBlocked {
		t.Fatalf("bare run after retry failure must fail, got %+v", bare)
	}
}

func TestTargetedProofRejectsNativeCachedStream(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	repo := initTargetedProofRepo(t, nil, targetedReviewedTOML)
	gd := impactGitDir(t, repo)

	if base := Run(Options{ExplicitCwd: repo}); base.ExitCode != 0 {
		t.Fatalf("baseline = %+v", base)
	}
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// cached check\nfunc Val() int { return dep.Base() + 1 }\n")
	initialTree, ok := git.WorktreeTreeHashForRoot(repo)
	if !ok {
		t.Fatal("tree hash failed")
	}
	cfg, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	baseline, ok := storage.LoadImpactBaseline(storage.ImpactBaselinePath(gd))
	if !ok {
		t.Fatal("baseline missing")
	}
	cachedStream := strings.Join([]string{
		`{"Action":"start","Package":"example.com/tp/pkg/a"}`,
		`{"Action":"run","Package":"example.com/tp/pkg/a","Test":"TestA"}`,
		`{"Action":"pass","Package":"example.com/tp/pkg/a","Test":"TestA"}`,
		`{"Action":"output","Package":"example.com/tp/pkg/a","Output":"ok  \texample.com/tp/pkg/a\t(cached)\n"}`,
		`{"Action":"pass","Package":"example.com/tp/pkg/a"}`,
	}, "\n")
	prep := targetedGoProofPlan{
		eligible:    true,
		gitDir:      gd,
		baseline:    baseline,
		fingerprint: baseline.Fingerprint,
		moduleArg:   "./pkg/a",
	}
	proofs := buildTargetedGoProofs(context.Background(), repo, cfg, initialTree, prep, []process.Result{{Stdout: cachedStream}}, Options{})
	if len(proofs) != 0 {
		t.Fatalf("native (cached) stream must never produce UnitProof, got %+v", proofs)
	}
}

func TestTargetedProofLinkedWorktreeIsolation(t *testing.T) {
	clearScopedCIEnv(t)
	counter := filepath.Join(t.TempDir(), "wt-counts.txt")
	t.Setenv("DFS_COUNT_FILE", counter)
	t.Setenv("MY_TEST_SWITCH", "")

	primary := initTargetedProofRepo(t, nil, targetedReviewedTOML)
	if base := Run(Options{ExplicitCwd: primary}); base.ExitCode != 0 {
		t.Fatalf("primary baseline = %+v", base)
	}
	secondary := filepath.Join(t.TempDir(), "secondary-wt")
	cmd := exec.Command("git", "-C", primary, "worktree", "add", "-b", "wt/isolation", secondary)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", primary, "worktree", "remove", "--force", secondary).Run()
	})

	edit := "package a\nimport \"example.com/tp/pkg/dep\"\n// wt edit\nfunc Val() int { return dep.Base() + 1 }\n"
	scopedWrite(t, primary, "pkg/a/a.go", edit)
	scopedWrite(t, secondary, "pkg/a/a.go", edit)

	_ = os.Remove(counter)
	if res := Run(Options{ExplicitCwd: primary, Target: strPtr("./pkg/a")}); res.ExitCode != 0 || res.ProofSaved != 1 {
		t.Fatalf("primary targeted pass = %+v", res)
	}
	if countLinesIn(t, counter, "a") != 1 {
		t.Fatalf("expected primary targeted count=1")
	}

	// Secondary worktree has its own <git-dir> and must NOT reuse primary's proof.
	secRun := Run(Options{ExplicitCwd: secondary})
	if secRun.ExitCode != 0 || secRun.Source != receipt.ProvenanceExecuted {
		t.Fatalf("secondary worktree must not reuse primary proof: %+v", secRun)
	}
	if countLinesIn(t, counter, "a") != 2 {
		t.Fatalf("expected secondary to execute pkg/a freshly (total count=2), got %d", countLinesIn(t, counter, "a"))
	}
}

func TestTargetedProofMidRunTreeChangeSavesNoProof(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	armFile := filepath.Join(t.TempDir(), "arm-dirty")
	t.Setenv("DFS_COUNT_FILE", "")
	repo := initTargetedProofRepo(t, map[string]string{
		"pkg/dirty/dirty.go": "package dirty\nfunc V() int { return 1 }\n",
		"pkg/dirty/dirty_test.go": `package dirty
import (
	"os"
	"testing"
)
func TestDirty(t *testing.T) {
	if _, err := os.Stat(` + "`" + filepath.ToSlash(armFile) + "`" + `); err == nil {
		if err := os.WriteFile("marker.txt", []byte("dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
`,
	}, targetedReviewedTOML)
	gd := impactGitDir(t, repo)

	if base := Run(Options{ExplicitCwd: repo}); base.ExitCode != 0 {
		t.Fatalf("baseline = %+v", base)
	}
	if err := os.WriteFile(armFile, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	scopedWrite(t, repo, "pkg/dirty/dirty.go", "package dirty\n// edit\nfunc V() int { return 1 }\n")
	res := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/dirty")})
	if res.ExitCode == 0 || res.Kind != KindBlocked || !strings.Contains(res.Reason, "worktree changed") {
		t.Fatalf("expected mid-run worktree change block, got %+v", res)
	}
	if uc, ok := storage.LoadUnitCache(storage.UnitCachePath(gd)); ok {
		if _, exists := uc.UnitProofs["example.com/tp/pkg/dirty"]; exists {
			t.Fatalf("mid-run tree edit must not save UnitProof: %+v", uc.UnitProofs)
		}
	}
}

func TestTargetedProofAlwaysRunTriggersAndBypassFlags(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	tomlCfg := `
[tests]
command = ["go", "test", "./..."]

[tests.impact]
enabled = true
max_affected_ratio = 0.8
always_run = ["./pkg/c"]

[[tests.impact.triggers]]
name = "uncached-trig"
paths = ["pkg/a/**"]
packages = ["./pkg/b"]
cacheable = false

[[tests.impact.triggers]]
name = "tree-bound-trig"
paths = ["pkg/a/**"]
packages = ["./pkg/d"]
cacheable = true

[tests.cache]
env_keys = ["MY_TEST_SWITCH"]
max_full_entries = 4
`
	repo := initTargetedProofRepo(t, map[string]string{
		"docs/note.txt": "hello\n",
	}, tomlCfg)
	if base := Run(Options{ExplicitCwd: repo}); base.ExitCode != 0 {
		t.Fatalf("baseline = %+v", base)
	}
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit\nfunc Val() int { return dep.Base() + 1 }\n")

	// always_run and cacheable=false trigger targets must NOT save UnitProof.
	if res := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/c")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("always_run unit must not save proof: %+v", res)
	}
	if res := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/b")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("non-cacheable trigger unit must not save proof: %+v", res)
	}
	// cacheable=true trigger target saves a tree-bound proof.
	if res := Run(Options{ExplicitCwd: repo, Target: strPtr("./pkg/d")}); res.ExitCode != 0 || res.ProofSaved != 1 {
		t.Fatalf("cacheable trigger unit should save tree-bound proof: %+v", res)
	}
	// Check stored proof uses TreeBoundUnitHash (so editing an unrelated file pkg/e misses it).
	gd := impactGitDir(t, repo)
	uc, ok := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if !ok {
		t.Fatal("missing unit cache")
	}
	dProof, exists := uc.UnitProofs["example.com/tp/pkg/d"]
	if !exists {
		t.Fatalf("expected pkg/d proof saved: %+v", uc.UnitProofs)
	}
	curTree, ok := git.WorktreeTreeHashForRoot(repo)
	if !ok {
		t.Fatal("tree hash failed")
	}
	wantTreeBound := reuse.ComputeTreeBoundUnitHash("example.com/tp/pkg/d", testplan.GoUnitArgv("example.com/tp/pkg/d", ""), curTree)
	if dProof.UnitHash != wantTreeBound {
		t.Fatalf("cacheable trigger proof must use TreeBoundUnitHash:\ngot=%s\nwant=%s", dProof.UnitHash, wantTreeBound)
	}
	// Confirm --fresh and --acceptance never reuse saved proofs.
	fresh := Run(Options{ExplicitCwd: repo, Fresh: true})
	if fresh.ExitCode != 0 || fresh.Scope != "all" || fresh.Source != receipt.ProvenanceExecuted {
		t.Fatalf("--fresh must bypass cache and run full: %+v", fresh)
	}
	acc := Run(Options{ExplicitCwd: repo, Acceptance: true})
	if acc.ExitCode == 0 {
		t.Fatalf("--acceptance without acceptance_command must block: %+v", acc)
	}
}
