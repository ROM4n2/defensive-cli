package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func initImpactRunRepo(t *testing.T, tomlBody string) string {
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
	runGit("config", "user.name", "Impact Test")
	runGit("config", "user.email", "impact@example.invalid")
	runGit("config", "commit.gpgsign", "false")

	files := map[string]string{
		"go.mod": "module example.com/imp\n\ngo 1.24.0\n",
		".dfs.toml": tomlBody,
		"pkg/a/a.go": "package a\nfunc Val() int { return 1 }\n",
		"pkg/a/a_test.go": `package a
import (
	"os"
	"testing"
)
func TestA(t *testing.T) {
	if os.Getenv("MY_TEST_SWITCH") == "fail" {
		t.Fatal("switch failed")
	}
	if Val() != 1 { t.Fatal("bad") }
}
`,
		"pkg/b/b.go": "package b\nfunc Val() int { return 2 }\n",
		"pkg/b/b_test.go": "package b\nimport \"testing\"\nfunc TestB(t *testing.T) { if Val() != 2 { t.Fatal(\"bad\") } }\n",
		"pkg/c/c.go": "package c\nfunc Val() int { return 3 }\n",
		"pkg/c/c_test.go": "package c\nimport \"testing\"\nfunc TestC(t *testing.T) { if Val() != 3 { t.Fatal(\"bad\") } }\n",
		"pkg/d/d.go": "package d\nfunc Val() int { return 4 }\n",
		"pkg/d/d_test.go": "package d\nimport \"testing\"\nfunc TestD(t *testing.T) { if Val() != 4 { t.Fatal(\"bad\") } }\n",
		"pkg/e2e/e2e_test.go": "package e2e\nimport \"testing\"\nfunc TestE2E(t *testing.T) {}\n",
		"docs/readme.md": "# docs\n",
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
	runGit("commit", "-qm", "seed")
	return repo
}

func impactGitDir(t *testing.T, repo string) string {
	t.Helper()
	dir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("git dir failed")
	}
	return dir
}

const impactTestTOML = `
[tests]
command = ["go", "test", "./..."]

[tests.scopes]
allow_no_tests = true
no_test_paths = ["docs/**"]

[tests.impact]
enabled = true
max_affected_ratio = 0.7

[[tests.impact.triggers]]
name = "e2e-edge"
paths = ["pkg/a/**"]
packages = ["./pkg/e2e"]

[tests.cache]
max_full_entries = 4
`

func TestImpactRunColdBaselineImpactMixedAndScopesFastPath(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	repo := initImpactRunRepo(t, impactTestTOML)
	gd := impactGitDir(t, repo)

	// 1. Cold run without baseline falls back to full all and persists baseline + executed source.
	cold := Run(Options{ExplicitCwd: repo})
	if cold.ExitCode != 0 || cold.Kind != KindVerified || cold.Scope != "all" {
		t.Fatalf("cold run = %+v", cold)
	}
	if !cold.ImpactFallback || !strings.Contains(cold.Notice, "baseline") {
		t.Fatalf("cold fallback notice = %q impactFallback=%v", cold.Notice, cold.ImpactFallback)
	}
	if cold.Source != receipt.ProvenanceExecuted {
		t.Fatalf("cold source = %q, want executed", cold.Source)
	}
	base, ok := storage.LoadImpactBaseline(storage.ImpactBaselinePath(gd))
	if !ok || base.Tree != cold.TreeHash {
		t.Fatalf("baseline not persisted: ok=%v base.Tree=%s cold.Tree=%s", ok, base.Tree, cold.TreeHash)
	}
	rec := storage.Load(storage.StatePath(gd))
	if rec.Target != "all" || rec.Source != receipt.ProvenanceExecuted || rec.BaselineTree != cold.TreeHash {
		t.Fatalf("cold receipt = %+v", rec)
	}

	// 2. Edit pkg/a/a.go -> impact selects pkg/a + trigger pkg/e2e (2/5), executed.
	scopedWrite(t, repo, "pkg/a/a.go", "package a\n// edit 1\nfunc Val() int { return 1 }\n")
	first := Run(Options{ExplicitCwd: repo})
	if first.ExitCode != 0 || first.Kind != KindVerified || first.Scope != "impact:2/5" {
		t.Fatalf("first impact run = %+v", first)
	}
	if first.Source != receipt.ProvenanceExecuted || first.BaselineTree != cold.TreeHash {
		t.Fatalf("first provenance = source:%q base:%s", first.Source, first.BaselineTree)
	}
	if first.ImpactSummary == nil || first.ImpactSummary.Ran != 2 || first.ImpactSummary.Reused != 0 || first.ImpactSummary.Total != 5 {
		t.Fatalf("first summary = %+v", first.ImpactSummary)
	}

	// 3. Edit independent pkg/b/b.go -> reuses pkg/a UnitProof, executes pkg/b + non-cacheable trigger pkg/e2e -> mixed.
	scopedWrite(t, repo, "pkg/b/b.go", "package b\n// edit 2\nfunc Val() int { return 2 }\n")
	second := Run(Options{ExplicitCwd: repo})
	if second.ExitCode != 0 || second.Kind != KindVerified || second.Scope != "impact:3/5" {
		t.Fatalf("second impact run = %+v", second)
	}
	if second.Source != receipt.ProvenanceMixed || second.BaselineTree != cold.TreeHash {
		t.Fatalf("second provenance = source:%q base:%s (want mixed)", second.Source, second.BaselineTree)
	}
	if second.ImpactSummary == nil || second.ImpactSummary.Ran != 2 || second.ImpactSummary.Reused != 1 || second.ImpactSummary.Total != 5 {
		t.Fatalf("second summary = %+v", second.ImpactSummary)
	}

	// 4. Doc-only edit immediately after impact: hits [tests.scopes] fast path!
	scopedWrite(t, repo, "docs/readme.md", "# updated docs\n")
	docs := Run(Options{ExplicitCwd: repo})
	if docs.ExitCode != 0 || docs.Kind != KindVerified || docs.Scope != "scoped:docs-only" {
		t.Fatalf("docs-only after impact = %+v", docs)
	}
}

func TestImpactRunFullCacheAcrossTerminalNoiseAndEnvSwitchInvalidation(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	t.Setenv("WT_SESSION", "session-1")
	t.Setenv("SHLVL", "1")
	repo := initImpactRunRepo(t, impactTestTOML+"\nenv_keys = [\"MY_TEST_SWITCH\"]\n")
	gd := impactGitDir(t, repo)

	base := Run(Options{ExplicitCwd: repo})
	if base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("baseline failed: %+v", base)
	}

	// The repository explicitly reviewed its test env keys, so terminal noise can be omitted.
	t.Setenv("WT_SESSION", "session-2")
	t.Setenv("SHLVL", "9")
	hit := Run(Options{ExplicitCwd: repo})
	if hit.ExitCode != 0 || hit.Kind != KindReused || hit.Source != receipt.ProvenanceReused {
		t.Fatalf("expected reused full hit across terminal noise, got %+v", hit)
	}

	// Declared test switch (#103) must MISS cache, fail, revoke receipt + FullEntries, and record LastFailedUnits.
	t.Setenv("MY_TEST_SWITCH", "fail")
	failed := Run(Options{ExplicitCwd: repo})
	if failed.ExitCode == 0 || failed.Kind != KindBlocked {
		t.Fatalf("expected failure on MY_TEST_SWITCH=fail, got %+v", failed)
	}
	recAfterFail := storage.Load(storage.StatePath(gd))
	if recAfterFail.TreeHash != "" {
		t.Fatalf("receipt must be revoked on failure: %+v", recAfterFail)
	}
	uc, ok := storage.LoadUnitCache(storage.UnitCachePath(gd))
	if !ok {
		t.Fatal("unit cache should persist LastFailedUnits after failure")
	}
	if len(uc.FullEntries) != 0 {
		t.Fatalf("failed tree must be evicted from FullEntries: %+v", uc.FullEntries)
	}
	foundA := false
	for _, id := range uc.LastFailedUnits {
		if strings.HasSuffix(id, "/pkg/a") {
			foundA = true
		}
	}
	if !foundA {
		t.Fatalf("expected pkg/a in LastFailedUnits, got %v", uc.LastFailedUnits)
	}
}

func TestImpactRunBypassFallbackAndCanceledNoReceipt(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	repo := initImpactRunRepo(t, impactTestTOML)
	gd := impactGitDir(t, repo)

	cold := Run(Options{ExplicitCwd: repo})
	if cold.ExitCode != 0 || cold.Scope != "all" {
		t.Fatalf("cold failed: %+v", cold)
	}

	// Deleted file falls back to full all and refreshes baseline.
	if err := os.Remove(filepath.Join(repo, "pkg/d/d_test.go")); err != nil {
		t.Fatal(err)
	}
	del := Run(Options{ExplicitCwd: repo})
	if del.ExitCode != 0 || del.Scope != "all" || !del.ImpactFallback || !strings.Contains(strings.ToLower(del.Notice), "deleted") {
		t.Fatalf("deleted fallback = %+v", del)
	}

	// Fresh bypasses cache and runs full all.
	fresh := Run(Options{ExplicitCwd: repo, Fresh: true})
	if fresh.ExitCode != 0 || fresh.Kind != KindVerified || fresh.Scope != "all" || !fresh.ImpactFallback {
		t.Fatalf("fresh bypass = %+v", fresh)
	}

	// CI bypasses cache and runs full all.
	t.Setenv("CI", "1")
	ci := Run(Options{ExplicitCwd: repo})
	if ci.ExitCode != 0 || ci.Kind != KindVerified || ci.Scope != "all" || !ci.ImpactFallback {
		t.Fatalf("CI bypass = %+v", ci)
	}
	t.Setenv("CI", "")

	// Pre-canceled context issues no receipt and fails closed.
	scopedWrite(t, repo, "pkg/c/c.go", "package c\n// cancel\nfunc Val() int { return 3 }\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := Run(Options{ExplicitCwd: repo, Context: ctx})
	if canceled.ExitCode == 0 || canceled.Kind != KindBlocked {
		t.Fatalf("canceled run must block: %+v", canceled)
	}
	rec := storage.Load(storage.StatePath(gd))
	if rec.TreeHash == canceled.TreeHash && canceled.TreeHash != "" {
		t.Fatalf("canceled run must not sign receipt: %+v", rec)
	}
}

func TestImpactRunRedCardRegressions(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")

	// Red Card 1: custom go test flags (e.g. -short) must fall back to full suite and never be dropped.
	flagsTOML := `
[tests]
command = ["go", "test", "-short", "./..."]

[tests.impact]
enabled = true
max_affected_ratio = 0.7
`
	repoFlags := initImpactRunRepo(t, flagsTOML)
	coldFlags := Run(Options{ExplicitCwd: repoFlags})
	if coldFlags.ExitCode != 0 || coldFlags.Scope != "all" || !coldFlags.ImpactFallback || !strings.Contains(coldFlags.Notice, "custom go test flags") {
		t.Fatalf("custom flag cold run = %+v", coldFlags)
	}
	scopedWrite(t, repoFlags, "pkg/a/a.go", "package a\n// edit\nfunc Val() int { return 1 }\n")
	secondFlags := Run(Options{ExplicitCwd: repoFlags})
	if secondFlags.ExitCode != 0 || secondFlags.Scope != "all" || !secondFlags.ImpactFallback || !strings.Contains(secondFlags.Notice, "custom go test flags") {
		t.Fatalf("custom flag edit run must fall back without dropping flags: %+v", secondFlags)
	}

	// Red Card 1b: GOFLAGS (e.g. -tags=integration) must also fail closed to full suite without poisoning baseline.
	repoGoFlags := initImpactRunRepo(t, impactTestTOML)
	t.Setenv("GOFLAGS", "-short")
	gfRes := Run(Options{ExplicitCwd: repoGoFlags})
	if gfRes.ExitCode != 0 || gfRes.Scope != "all" || !gfRes.ImpactFallback {
		t.Fatalf("GOFLAGS run must fall back to full all: %+v", gfRes)
	}
	if _, ok := storage.LoadImpactBaseline(storage.ImpactBaselinePath(impactGitDir(t, repoGoFlags))); ok {
		t.Fatal("GOFLAGS run must not save an impact baseline")
	}
	t.Setenv("GOFLAGS", "")

	// Red Card 3: deleting a previously-failing package clears LastFailedUnits on the subsequent full pass.
	repoDel := initImpactRunRepo(t, impactTestTOML)
	gdDel := impactGitDir(t, repoDel)
	if base := Run(Options{ExplicitCwd: repoDel}); base.ExitCode != 0 {
		t.Fatalf("seed baseline failed: %+v", base)
	}
	t.Setenv("MY_TEST_SWITCH", "fail")
	scopedWrite(t, repoDel, "pkg/a/a.go", "package a\n// trigger failure\nfunc Val() int { return 1 }\n")
	if failed := Run(Options{ExplicitCwd: repoDel}); failed.ExitCode == 0 {
		t.Fatalf("expected failure on MY_TEST_SWITCH=fail: %+v", failed)
	}
	t.Setenv("MY_TEST_SWITCH", "")
	if err := os.RemoveAll(filepath.Join(repoDel, "pkg/a")); err != nil {
		t.Fatal(err)
	}
	fullAfterDel := Run(Options{ExplicitCwd: repoDel})
	if fullAfterDel.ExitCode != 0 || fullAfterDel.Scope != "all" {
		t.Fatalf("full run after deleting failing pkg = %+v", fullAfterDel)
	}
	ucDel, ok := storage.LoadUnitCache(storage.UnitCachePath(gdDel))
	if !ok {
		t.Fatal("expected unit cache after full pass")
	}
	if len(ucDel.LastFailedUnits) != 0 {
		t.Fatalf("full pass must clear stale LastFailedUnits, got %v", ucDel.LastFailedUnits)
	}

	// Red Card 4: unwritable dfs-unit-cache.json must surface cache invalidation failure on impact failure.
	repoErr := initImpactRunRepo(t, impactTestTOML)
	gdErr := impactGitDir(t, repoErr)
	if base := Run(Options{ExplicitCwd: repoErr}); base.ExitCode != 0 {
		t.Fatalf("seed baseline failed: %+v", base)
	}
	ucPath := storage.UnitCachePath(gdErr)
	if err := os.Remove(ucPath); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(ucPath, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MY_TEST_SWITCH", "fail")
	scopedWrite(t, repoErr, "pkg/a/a.go", "package a\n// fail with unwritable cache\nfunc Val() int { return 1 }\n")
	failRes := Run(Options{ExplicitCwd: repoErr})
	if failRes.ExitCode == 0 || !strings.Contains(failRes.Reason, "Cache invalidation incomplete:") {
		t.Fatalf("expected Cache invalidation incomplete diagnostic, got %+v", failRes)
	}
}
