package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestScopedAttemptFailureRequiresNewFullBaseline(t *testing.T) {
	e2eParallel(t)
	repo := seedImpactE2ERepo(t)
	cfg := strings.Replace(e2eImpactTOML, `"go", "test", "./..."`, `"go", "test", "-count=1", "./..."`, 1)
	cfg = strings.Replace(cfg, "[tests.cache]", "[tests.cache]\nenv_keys = []", 1)
	cfg += "\n[tests.scopes]\nallow_no_tests = true\nno_test_paths = [\"docs/**\"]\n"
	writeFile(t, filepath.Join(repo, ".dfs.toml"), cfg)
	doc := filepath.Join(repo, "docs/readme.md")
	writeFile(t, doc, "# Seed\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "scope fixture")
	passEnv := withEnv(map[string]string{"MY_TEST_SWITCH": ""})
	failEnv := withEnv(map[string]string{"MY_TEST_SWITCH": "fail"})
	withoutCI := withUnset(unsetCIEnv()...)

	runCLI(t, repo, 0, []string{"run"}, passEnv, withoutCI)
	writeFile(t, filepath.Join(repo, "pkg/a/a.go"), "package a\n// impact edit\nfunc Val() int { return 1 }\n")
	impact := runCLI(t, repo, 0, []string{"run"}, passEnv, withoutCI)
	if !strings.Contains(impact.Stdout, "verified: impact:2/5") {
		t.Fatalf("fixture should seed an impact receipt: %s", impact.Stdout)
	}

	// The old receipt is valid for the earlier tree, but the later docs-only
	// tree has a real, observed failing target. It must not inherit the receipt.
	writeFile(t, doc, "# Updated\n")
	failed := runCLI(t, repo, 1, []string{"run", "./pkg/a"}, failEnv, withoutCI)
	if !strings.Contains(failed.Stdout+failed.Stderr, "switch forced failure") {
		t.Fatalf("targeted execution did not observe failure: %+v", failed)
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, failEnv, withoutCI)

	// A subsequent targeted success is not an ordinary full verification.
	runCLI(t, repo, 0, []string{"run", "./pkg/a"}, passEnv, withoutCI)
	bare := runCLI(t, repo, 1, []string{"run"}, failEnv, withoutCI)
	if !strings.Contains(bare.Stdout+bare.Stderr, "switch forced failure") {
		t.Fatalf("bare run did not execute the known failed target: %+v", bare)
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, failEnv, withoutCI)

	// Only positive full evidence restores the fast docs-only path.
	full := runCLI(t, repo, 0, []string{"run"}, passEnv, withoutCI)
	if !strings.Contains(full.Stdout, "verified: all @ tree") {
		t.Fatalf("expected a real full baseline after failure: %+v", full)
	}
	writeFile(t, doc, "# More updates\n")
	scoped := runCLI(t, repo, 0, []string{"run"}, passEnv, withoutCI)
	if !strings.Contains(scoped.Stdout, "verified: scoped:docs-only") {
		t.Fatalf("successful full verification should restore scoped feedback: %+v", scoped)
	}
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, passEnv, withoutCI)
}

func TestScopesOnlyRecoveryExecutesGoWithoutNativeCache(t *testing.T) {
	e2eParallel(t)
	repo := seedImpactE2ERepo(t)
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]
[tests.scopes]
allow_no_tests = true
no_test_paths = ["docs/**"]
`)
	doc := filepath.Join(repo, "docs/readme.md")
	writeFile(t, doc, "# Seed\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "scopes only fixture")
	passEnv := withEnv(map[string]string{"MY_TEST_SWITCH": ""})
	failEnv := withEnv(map[string]string{"MY_TEST_SWITCH": "fail"})
	withoutCI := withUnset(unsetCIEnv()...)
	runCLI(t, repo, 0, []string{"run"}, passEnv, withoutCI)
	writeFile(t, doc, "# Edited\n")
	runCLI(t, repo, 1, []string{"run", "./pkg/a"}, failEnv, withoutCI)
	recovered := runCLI(t, repo, 0, []string{"run"}, passEnv, withoutCI)
	if !strings.Contains(recovered.Stdout, "verified: all @ tree") || strings.Contains(recovered.Stdout, "(cached)") {
		t.Fatalf("ordinary full recovery should execute uncached native suite: %+v", recovered)
	}
	writeFile(t, doc, "# Edited again\n")
	if got := runCLI(t, repo, 0, []string{"run"}, passEnv, withoutCI); !strings.Contains(got.Stdout, "scoped:docs-only") {
		t.Fatalf("scope feedback not restored: %+v", got)
	}
}
