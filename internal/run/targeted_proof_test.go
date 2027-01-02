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
		"go.mod":         "module example.com/tp\n\ngo 1.24.0\n",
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
		scopedWrite(t, repo, rel, body)
	}
	runGit("add", "-A")
	runGit("commit", "-qm", "seed targeted proof repo")
	return repo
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
