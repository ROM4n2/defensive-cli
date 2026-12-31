package run

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func latestImpactFallbackEvent(t *testing.T, gitDir string) storage.CLIEvent {
	t.Helper()
	events := storage.LoadCLIEvents(storage.CLIEventsPath(gitDir))
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind == storage.CLIEventImpactFallback {
			return events[i]
		}
	}
	t.Fatalf("expected impact_fallback event in %s, got %+v", gitDir, events)
	return storage.CLIEvent{}
}

func assertNoLeakAndNoPathRewrite(t *testing.T, label, msg string, secrets ...string) {
	t.Helper()
	if strings.Contains(msg, "<path>") {
		t.Fatalf("%s unexpectedly rewritten by path sanitizer: %q", label, msg)
	}
	for _, s := range secrets {
		if s != "" && strings.Contains(msg, s) {
			t.Fatalf("%s leaked %q in %q", label, s, msg)
		}
	}
}

func TestImpactFingerprintDiagnosticsGo(t *testing.T) {
	clearScopedCIEnv(t)
	secretKey := "DFS_DIAG_GO_SECRET_KEY"
	secretVal := "go-secret-value-777"
	t.Setenv(secretKey, "initial")

	repo := initImpactRunRepo(t, impactTestTOML)
	gd := impactGitDir(t, repo)
	basePath := storage.ImpactBaselinePath(gd)

	// Cold run stores fingerprint_parts without leaking env names/values.
	cold := Run(Options{ExplicitCwd: repo})
	if cold.ExitCode != 0 || cold.Scope != "all" {
		t.Fatalf("cold run failed: %+v", cold)
	}
	rawBase, err := os.ReadFile(basePath)
	if err != nil {
		t.Fatal(err)
	}
	assertNoLeakAndNoPathRewrite(t, "baseline json", string(rawBase), secretKey, "initial")
	base, ok := storage.LoadImpactBaseline(basePath)
	if !ok || base.FingerprintParts == nil || !storageToReuseFingerprintParts(base.FingerprintParts).Complete() || len(base.FingerprintParts.EnvCategoryHashes) == 0 {
		t.Fatalf("expected complete fingerprint_parts with category hashes in Go baseline: ok=%v parts=%+v", ok, base.FingerprintParts)
	}

	// Env change under full-env policy reports component without leaking raw key/value.
	t.Setenv(secretKey, secretVal)
	envMiss := Run(Options{ExplicitCwd: repo})
	if envMiss.ExitCode != 0 || envMiss.Scope != "all" || !envMiss.ImpactFallback {
		t.Fatalf("expected full fallback on env change: %+v", envMiss)
	}
	wantEnv := "env changed under full-env policy; review and set [tests.cache].env_keys to stabilize across sessions (categories: other)"
	if envMiss.Notice != wantEnv {
		t.Fatalf("Go env fallback notice = %q, want %q", envMiss.Notice, wantEnv)
	}
	ev := latestImpactFallbackEvent(t, gd)
	if ev.Detail != wantEnv {
		t.Fatalf("Go fallback event detail = %q, want %q", ev.Detail, wantEnv)
	}
	assertNoLeakAndNoPathRewrite(t, "go notice", envMiss.Notice, secretKey, secretVal)
	assertNoLeakAndNoPathRewrite(t, "go event", ev.Detail, secretKey, secretVal)

	// Legacy baseline lacking fingerprint_parts falls back cleanly.
	var rawMap map[string]any
	if err := json.Unmarshal(rawBase, &rawMap); err != nil {
		t.Fatal(err)
	}
	delete(rawMap, "fingerprint_parts")
	rawMap["fingerprint"] = "legacy-stale-fp"
	legacyBytes, err := json.Marshal(rawMap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(basePath, legacyBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	// Clear FullEntries LRU so the run reaches baseline fingerprint comparison.
	if err := storage.DiscardUnitCache(storage.UnitCachePath(gd)); err != nil {
		t.Fatal(err)
	}
	legacyRun := Run(Options{ExplicitCwd: repo})
	wantLegacy := "impact baseline fingerprint changed (full-env policy; review and set [tests.cache].env_keys to stabilize across sessions)"
	if legacyRun.Notice != wantLegacy {
		t.Fatalf("Go legacy fallback notice = %q, want %q", legacyRun.Notice, wantLegacy)
	}
	assertNoLeakAndNoPathRewrite(t, "go legacy notice", legacyRun.Notice, secretKey, secretVal)

	// Explicit env_keys allowlist: key-list change reports policy change, value change reports allowlist env change.
	allowTOML := strings.Replace(impactTestTOML, "max_full_entries = 4", "max_full_entries = 4\nenv_keys = [\""+secretKey+"\"]", 1)
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte(allowTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	policyRun := Run(Options{ExplicitCwd: repo})
	if !strings.Contains(policyRun.Notice, "env_keys policy changed") {
		t.Fatalf("expected policy change notice, got %q", policyRun.Notice)
	}
	assertNoLeakAndNoPathRewrite(t, "go policy notice", policyRun.Notice, secretKey, secretVal)

	t.Setenv(secretKey, "rotated-value-888")
	allowEnvMiss := Run(Options{ExplicitCwd: repo})
	wantAllowEnv := "env changed under [tests.cache].env_keys allowlist (categories: other)"
	if allowEnvMiss.Notice != wantAllowEnv {
		t.Fatalf("expected allowlist env notice %q, got %q", wantAllowEnv, allowEnvMiss.Notice)
	}
	assertNoLeakAndNoPathRewrite(t, "go allowlist notice", allowEnvMiss.Notice, secretKey, "rotated-value-888")

	allowTOML2 := strings.Replace(allowTOML, `env_keys = ["`+secretKey+`"]`, `env_keys = ["`+secretKey+`", "SECOND_KEY"]`, 1)
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte(allowTOML2), 0o644); err != nil {
		t.Fatal(err)
	}
	keyListRun := Run(Options{ExplicitCwd: repo})
	if keyListRun.Notice != "env_keys policy changed" {
		t.Fatalf("expected key-list policy change notice, got %q", keyListRun.Notice)
	}
	assertNoLeakAndNoPathRewrite(t, "go key-list notice", keyListRun.Notice, secretKey, "SECOND_KEY")
}

func TestImpactFingerprintDiagnosticsNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	clearScopedCIEnv(t)
	secretKey := "DFS_DIAG_NODE_SECRET_KEY"
	secretVal := "node-secret-value-555"
	t.Setenv(secretKey, "initial")

	tomlBody := `
[tests]
command = ["node", "node_modules/vitest/vitest.js", "run"]

[tests.impact]
enabled = true
adapter = "vitest"
max_affected_ratio = 0.6

[tests.cache]
max_full_entries = 4
`
	pkgJSON := nodeVitestPkgJSON
	repo := initNodeImpactRepo(t, tomlBody, pkgJSON)
	gd := impactGitDir(t, repo)

	cold := Run(Options{ExplicitCwd: repo})
	if cold.ExitCode != 0 || cold.Scope != "all" {
		t.Fatalf("node cold run failed: %+v", cold)
	}
	base, ok := storage.LoadImpactBaseline(storage.ImpactBaselinePath(gd))
	if !ok || base.FingerprintParts == nil || !storageToReuseFingerprintParts(base.FingerprintParts).Complete() || len(base.FingerprintParts.EnvCategoryHashes) == 0 {
		t.Fatalf("expected complete fingerprint_parts with category hashes in Node baseline: ok=%v parts=%+v", ok, base.FingerprintParts)
	}

	t.Setenv(secretKey, secretVal)
	envMiss := Run(Options{ExplicitCwd: repo})
	if envMiss.ExitCode != 0 || envMiss.Scope != "all" || !envMiss.ImpactFallback {
		t.Fatalf("expected Node full fallback on env change: %+v", envMiss)
	}
	wantEnv := "env changed under full-env policy; review and set [tests.cache].env_keys to stabilize across sessions (categories: other)"
	if envMiss.Notice != wantEnv {
		t.Fatalf("Node env fallback notice = %q, want %q", envMiss.Notice, wantEnv)
	}
	// Verify Node event-logging parity fix (runNodeFullWithBaseline records impact_fallback).
	ev := latestImpactFallbackEvent(t, gd)
	if ev.Detail != wantEnv {
		t.Fatalf("Node fallback event detail = %q, want %q", ev.Detail, wantEnv)
	}
	assertNoLeakAndNoPathRewrite(t, "node notice", envMiss.Notice, secretKey, secretVal)
	assertNoLeakAndNoPathRewrite(t, "node event", ev.Detail, secretKey, secretVal)
}

func TestImpactFingerprintDiagnosticsPython(t *testing.T) {
	clearScopedCIEnv(t)
	secretKey := "DFS_DIAG_PY_SECRET_KEY"
	secretVal := "py-secret-value-999"
	t.Setenv(secretKey, "initial")

	root, stub, _ := initPythonImpactStubRepo(t, nil)
	gd, ok := git.Dir(root)
	if !ok {
		t.Fatal("missing git dir")
	}
	cfg := config.Config{
		TestCommand: []string{stub, "-q"},
		Impact: config.ImpactConfig{
			Configured:       true,
			Enabled:          true,
			Adapter:          "pytest",
			MaxAffectedRatio: 0.6,
		},
		Cache: config.CacheConfig{Configured: true, MaxFullEntries: 4},
	}
	plan := testplan.Plan{Label: "all", Argv: []string{stub, "-q"}}
	tree1, _ := git.WorktreeTreeHash(root)

	cold, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree1, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{Version: "test"})
	if !handled || cold.ExitCode != 0 || cold.Scope != "all" {
		t.Fatalf("python cold run failed: handled=%v res=%+v", handled, cold)
	}
	base, ok := storage.LoadImpactBaseline(storage.ImpactBaselinePath(gd))
	if !ok || base.FingerprintParts == nil || !storageToReuseFingerprintParts(base.FingerprintParts).Complete() || len(base.FingerprintParts.EnvCategoryHashes) == 0 {
		t.Fatalf("expected complete fingerprint_parts with category hashes in Python baseline: ok=%v parts=%+v", ok, base.FingerprintParts)
	}

	t.Setenv(secretKey, secretVal)
	envMiss, handled := runPythonImpactAndCache(context.Background(), root, cfg, plan, tree1, 0, zeroTime(), []invocation{{Argv: plan.Argv}}, Options{Version: "test"})
	if !handled || envMiss.ExitCode != 0 || envMiss.Scope != "all" || !envMiss.ImpactFallback {
		t.Fatalf("expected Python full fallback on env change: handled=%v res=%+v", handled, envMiss)
	}
	wantEnv := "env changed under full-env policy; review and set [tests.cache].env_keys to stabilize across sessions (categories: other)"
	if envMiss.Notice != wantEnv {
		t.Fatalf("Python env fallback notice = %q, want %q", envMiss.Notice, wantEnv)
	}
	ev := latestImpactFallbackEvent(t, gd)
	if ev.Detail != wantEnv {
		t.Fatalf("Python fallback event detail = %q, want %q", ev.Detail, wantEnv)
	}
	assertNoLeakAndNoPathRewrite(t, "python notice", envMiss.Notice, secretKey, secretVal)
	assertNoLeakAndNoPathRewrite(t, "python event", ev.Detail, secretKey, secretVal)
}
