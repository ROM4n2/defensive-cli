package runimpact

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/run"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestImpactRunColdBaselineImpactMixedAndScopesFastPath(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	repo := initImpactRunRepo(t, impactTestTOML)
	gd := impactGitDir(t, repo)

	// 1. Cold run without baseline falls back to full all and persists baseline + executed source.
	cold := run.Run(run.Options{ExplicitCwd: repo})
	if cold.ExitCode != 0 || cold.Kind != run.KindVerified || cold.Scope != "all" {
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
	first := run.Run(run.Options{ExplicitCwd: repo})
	if first.ExitCode != 0 || first.Kind != run.KindVerified || first.Scope != "impact:2/5" {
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
	second := run.Run(run.Options{ExplicitCwd: repo})
	if second.ExitCode != 0 || second.Kind != run.KindVerified || second.Scope != "impact:3/5" {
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
	docs := run.Run(run.Options{ExplicitCwd: repo})
	if docs.ExitCode != 0 || docs.Kind != run.KindVerified || docs.Scope != "scoped:docs-only" {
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

	base := run.Run(run.Options{ExplicitCwd: repo})
	if base.ExitCode != 0 || base.Scope != "all" {
		t.Fatalf("baseline failed: %+v", base)
	}

	// The repository explicitly reviewed its test env keys, so terminal noise can be omitted.
	t.Setenv("WT_SESSION", "session-2")
	t.Setenv("SHLVL", "9")
	hit := run.Run(run.Options{ExplicitCwd: repo})
	if hit.ExitCode != 0 || hit.Kind != run.KindReused || hit.Source != receipt.ProvenanceReused {
		t.Fatalf("expected reused full hit across terminal noise, got %+v", hit)
	}

	// Declared test switch (#103) must MISS cache, fail, revoke receipt + FullEntries, and record LastFailedUnits.
	t.Setenv("MY_TEST_SWITCH", "fail")
	failed := run.Run(run.Options{ExplicitCwd: repo})
	if failed.ExitCode == 0 || failed.Kind != run.KindBlocked {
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

	cold := run.Run(run.Options{ExplicitCwd: repo})
	if cold.ExitCode != 0 || cold.Scope != "all" {
		t.Fatalf("cold failed: %+v", cold)
	}

	// Deleted file falls back to full all and refreshes baseline.
	if err := os.Remove(filepath.Join(repo, "pkg/d/d_test.go")); err != nil {
		t.Fatal(err)
	}
	del := run.Run(run.Options{ExplicitCwd: repo})
	if del.ExitCode != 0 || del.Scope != "all" || !del.ImpactFallback || !strings.Contains(strings.ToLower(del.Notice), "deleted") {
		t.Fatalf("deleted fallback = %+v", del)
	}

	// Fresh bypasses cache and runs full all.
	fresh := run.Run(run.Options{ExplicitCwd: repo, Fresh: true})
	if fresh.ExitCode != 0 || fresh.Kind != run.KindVerified || fresh.Scope != "all" || !fresh.ImpactFallback {
		t.Fatalf("fresh bypass = %+v", fresh)
	}

	// CI bypasses cache and runs full all.
	t.Setenv("CI", "1")
	ci := run.Run(run.Options{ExplicitCwd: repo})
	if ci.ExitCode != 0 || ci.Kind != run.KindVerified || ci.Scope != "all" || !ci.ImpactFallback {
		t.Fatalf("CI bypass = %+v", ci)
	}
	t.Setenv("CI", "")

	// Pre-canceled context issues no receipt and fails closed.
	scopedWrite(t, repo, "pkg/c/c.go", "package c\n// cancel\nfunc Val() int { return 3 }\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := run.Run(run.Options{ExplicitCwd: repo, Context: ctx})
	if canceled.ExitCode == 0 || canceled.Kind != run.KindBlocked {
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
	coldFlags := run.Run(run.Options{ExplicitCwd: repoFlags})
	if coldFlags.ExitCode != 0 || coldFlags.Scope != "all" || !coldFlags.ImpactFallback || !strings.Contains(coldFlags.Notice, "custom go test flags") {
		t.Fatalf("custom flag cold run = %+v", coldFlags)
	}
	scopedWrite(t, repoFlags, "pkg/a/a.go", "package a\n// edit\nfunc Val() int { return 1 }\n")
	secondFlags := run.Run(run.Options{ExplicitCwd: repoFlags})
	if secondFlags.ExitCode != 0 || secondFlags.Scope != "all" || !secondFlags.ImpactFallback || !strings.Contains(secondFlags.Notice, "custom go test flags") {
		t.Fatalf("custom flag edit run must fall back without dropping flags: %+v", secondFlags)
	}

	// Red Card 1b: GOFLAGS (e.g. -tags=integration) must also fail closed to full suite without poisoning baseline.
	repoGoFlags := initImpactRunRepo(t, impactTestTOML)
	t.Setenv("GOFLAGS", "-short")
	gfRes := run.Run(run.Options{ExplicitCwd: repoGoFlags})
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
	if base := run.Run(run.Options{ExplicitCwd: repoDel}); base.ExitCode != 0 {
		t.Fatalf("seed baseline failed: %+v", base)
	}
	t.Setenv("MY_TEST_SWITCH", "fail")
	scopedWrite(t, repoDel, "pkg/a/a.go", "package a\n// trigger failure\nfunc Val() int { return 1 }\n")
	if failed := run.Run(run.Options{ExplicitCwd: repoDel}); failed.ExitCode == 0 {
		t.Fatalf("expected failure on MY_TEST_SWITCH=fail: %+v", failed)
	}
	t.Setenv("MY_TEST_SWITCH", "")
	if err := os.RemoveAll(filepath.Join(repoDel, "pkg/a")); err != nil {
		t.Fatal(err)
	}
	fullAfterDel := run.Run(run.Options{ExplicitCwd: repoDel})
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
	if base := run.Run(run.Options{ExplicitCwd: repoErr}); base.ExitCode != 0 {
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
	failRes := run.Run(run.Options{ExplicitCwd: repoErr})
	if failRes.ExitCode == 0 || !strings.Contains(failRes.Reason, "Cache invalidation incomplete:") {
		t.Fatalf("expected Cache invalidation incomplete diagnostic, got %+v", failRes)
	}
}
