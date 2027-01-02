package runproof

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/run"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func TestTargetedProofMultiModuleGo(t *testing.T) {
	clearScopedCIEnv(t)
	counter := filepath.Join(t.TempDir(), "mm-counts.txt")
	t.Setenv("DFS_COUNT_FILE", counter)
	t.Setenv("MY_TEST_SWITCH", "")

	repo := initTargetedProofRepo(t, map[string]string{
		"sub/go.mod":      "module example.com/tp/sub\n\ngo 1.24.0\n",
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

	base := run.Run(run.Options{ExplicitCwd: repo})
	if base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("multi-module baseline = %+v", base)
	}
	_ = os.Remove(counter)

	scopedWrite(t, repo, "sub/worker/w.go", "package worker\n// edit\nfunc W() int { return 7 }\n")
	t1 := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./sub/worker")})
	if t1.ExitCode != 0 || t1.Kind != run.KindTargeted || t1.ProofSaved != 1 {
		t.Fatalf("multi-module targeted run = %+v", t1)
	}
	if countLinesIn(t, counter, "sub") != 1 {
		t.Fatalf("expected sub count=1 after targeted run")
	}

	bare := run.Run(run.Options{ExplicitCwd: repo})
	if bare.ExitCode != 0 || bare.Kind != run.KindReused || bare.Source != receipt.ProvenanceReused {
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

	if base := run.Run(run.Options{ExplicitCwd: repo}); base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("baseline = %+v", base)
	}
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// retry edit\nfunc Val() int { return dep.Base() + 1 }\n")
	tPass := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if tPass.ExitCode != 0 || tPass.ProofSaved != 1 {
		t.Fatalf("expected initial targeted pass with proof saved, got %+v", tPass)
	}

	// Flip switch to fail and repeat same targeted pkg: must execute fresh, fail, and retire proof + baseline.
	t.Setenv("MY_TEST_SWITCH", "fail")
	tFail := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/a")})
	if tFail.ExitCode == 0 || tFail.Kind != run.KindBlocked {
		t.Fatalf("expected retry targeted failure, got %+v", tFail)
	}
	if !storage.ScopeBaselineInvalidated(gd) {
		t.Fatal("retry failure must mark ScopeBaselineInvalidated")
	}
	if uc, ok := storage.LoadUnitCache(storage.UnitCachePath(gd)); ok && len(uc.UnitProofs) != 0 {
		t.Fatalf("retry failure must retire UnitProofs: %+v", uc.UnitProofs)
	}
	// Bare run MUST re-run and fail (never reuse retired proof).
	bare := run.Run(run.Options{ExplicitCwd: repo})
	if bare.ExitCode == 0 || bare.Kind != run.KindBlocked {
		t.Fatalf("bare run after retry failure must fail, got %+v", bare)
	}
}

func TestTargetedProofLinkedWorktreeIsolation(t *testing.T) {
	clearScopedCIEnv(t)
	counter := filepath.Join(t.TempDir(), "wt-counts.txt")
	t.Setenv("DFS_COUNT_FILE", counter)
	t.Setenv("MY_TEST_SWITCH", "")

	primary := initTargetedProofRepo(t, nil, targetedReviewedTOML)
	if base := run.Run(run.Options{ExplicitCwd: primary}); base.ExitCode != 0 {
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
	if res := run.Run(run.Options{ExplicitCwd: primary, Target: strPtr("./pkg/a")}); res.ExitCode != 0 || res.ProofSaved != 1 {
		t.Fatalf("primary targeted pass = %+v", res)
	}
	if countLinesIn(t, counter, "a") != 1 {
		t.Fatalf("expected primary targeted count=1")
	}

	// Secondary worktree has its own <git-dir> and must NOT reuse primary's proof.
	secRun := run.Run(run.Options{ExplicitCwd: secondary})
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

	if base := run.Run(run.Options{ExplicitCwd: repo}); base.ExitCode != 0 {
		t.Fatalf("baseline = %+v", base)
	}
	if err := os.WriteFile(armFile, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	scopedWrite(t, repo, "pkg/dirty/dirty.go", "package dirty\n// edit\nfunc V() int { return 1 }\n")
	res := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/dirty")})
	if res.ExitCode == 0 || res.Kind != run.KindBlocked || !strings.Contains(res.Reason, "worktree changed") {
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
	if base := run.Run(run.Options{ExplicitCwd: repo}); base.ExitCode != 0 {
		t.Fatalf("baseline = %+v", base)
	}
	scopedWrite(t, repo, "pkg/a/a.go", "package a\nimport \"example.com/tp/pkg/dep\"\n// edit\nfunc Val() int { return dep.Base() + 1 }\n")

	// always_run and cacheable=false trigger targets must NOT save UnitProof.
	if res := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/c")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("always_run unit must not save proof: %+v", res)
	}
	if res := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/b")}); res.ExitCode != 0 || res.ProofSaved != 0 {
		t.Fatalf("non-cacheable trigger unit must not save proof: %+v", res)
	}
	// cacheable=true trigger target saves a tree-bound proof.
	if res := run.Run(run.Options{ExplicitCwd: repo, Target: strPtr("./pkg/d")}); res.ExitCode != 0 || res.ProofSaved != 1 {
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
	fresh := run.Run(run.Options{ExplicitCwd: repo, Fresh: true})
	if fresh.ExitCode != 0 || fresh.Scope != "all" || fresh.Source != receipt.ProvenanceExecuted {
		t.Fatalf("--fresh must bypass cache and run full: %+v", fresh)
	}
	acc := run.Run(run.Options{ExplicitCwd: repo, Acceptance: true})
	if acc.ExitCode == 0 {
		t.Fatalf("--acceptance without acceptance_command must block: %+v", acc)
	}
}
