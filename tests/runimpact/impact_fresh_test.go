package runimpact

import (
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/run"
)

func requireExecutedImpactFull(t *testing.T, result run.Result) {
	t.Helper()
	if result.ExitCode != 0 || result.Kind != run.KindVerified || result.Scope != "all" || result.Source != receipt.ProvenanceExecuted || strings.Contains(result.Tail, "(cached)") {
		t.Fatalf("expected actual uncached full verification, got %+v", result)
	}
}

func TestImpactFreshFullRunsNativeTestsAgain(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("GOFLAGS", "")
	t.Setenv("MY_TEST_SWITCH", "")
	repo := initImpactRunRepo(t, impactTestTOML)
	requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo}))
	requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo, Fresh: true}))
	requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo, Fresh: true}))
	// CI bypasses both DFS and native result caches, not just the DFS LRU.
	t.Setenv("CI", "1")
	requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo}))
	requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo}))
}

func TestImpactFullLRURespectsAlwaysRun(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("GOFLAGS", "")
	t.Setenv("MY_TEST_SWITCH", "")
	cfg := strings.Replace(impactTestTOML, "enabled = true", "enabled = true\nalways_run = [\"./pkg/a\"]", 1)
	repo := initImpactRunRepo(t, cfg)
	requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo}))
	requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo}))
}

func TestImpactFullLRURespectsLastFailedUnits(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("GOFLAGS", "")
	t.Setenv("MY_TEST_SWITCH", "")
	repo := initImpactRunRepo(t, impactTestTOML)
	requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo}))
	// Fail on a different tree so the old full-cache record is still eligible
	// by tree hash, but the latest failure must force actual verification.
	scopedWrite(t, repo, "pkg/c/c.go", "package c\nfunc Val() int { return 9 }\n")
	if got := run.Run(run.Options{ExplicitCwd: repo}); got.ExitCode == 0 {
		t.Fatalf("changed package should fail: %+v", got)
	}
	scopedWrite(t, repo, "pkg/c/c.go", "package c\nfunc Val() int { return 3 }\n")
	requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo}))
}

func TestImpactFullPreservesCustomCountAndFlags(t *testing.T) {
	clearScopedCIEnv(t)
	t.Setenv("MY_TEST_SWITCH", "")
	for _, item := range []struct{ name, command, goflags string }{
		{"configured", `["go", "test", "-count=2", "-short", "./..."]`, ""},
		{"environment", `["go", "test", "./..."]`, "-count=2 -short"},
	} {
		t.Run(item.name, func(t *testing.T) {
			t.Setenv("GOFLAGS", item.goflags)
			cfg := strings.Replace(impactTestTOML, `["go", "test", "./..."]`, item.command, 1)
			repo := initImpactRunRepo(t, cfg)
			// Verify the configured or GOFLAGS-supplied repeat count and -short
			// remain unchanged even when fresh bypasses result caches.
			scopedWrite(t, repo, "pkg/a/a_test.go", `package a
import ("os"; "testing")
var runs int
func TestA(t *testing.T) { if !testing.Short() { t.Fatal("lost -short") }; runs++ }
func TestMain(m *testing.M) { code := m.Run(); if runs != 2 { os.Exit(1) }; os.Exit(code) }
`)
			requireExecutedImpactFull(t, run.Run(run.Options{ExplicitCwd: repo, Fresh: true}))
		})
	}
}
