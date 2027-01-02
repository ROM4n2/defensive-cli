package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// Hold the cache key constant deliberately with an explicit env_keys allowlist:
// once execution has observed a contradictory result, no previously cached unit
// may resurrect that result even if the caller supplied an incomplete fingerprint.
func TestImpactTargetedFailureRetiresUnitCacheBeforeNextBareRun(t *testing.T) {
	e2eParallel(t)
	repo := seedImpactE2ERepo(t)
	cfg := strings.Replace(e2eImpactTOML, "[tests.cache]", "[tests.cache]\nenv_keys = []", 1)
	cfg = strings.Replace(cfg, `"go", "test", "./..."`, `"go", "test", "-count=1", "./..."`, 1)
	writeFile(t, filepath.Join(repo, ".dfs.toml"), cfg)
	runGit(t, repo, "add", ".dfs.toml")
	runGit(t, repo, "commit", "-qm", "configure constant fingerprint fixture")
	passEnv := withEnv(map[string]string{"MY_TEST_SWITCH": ""})
	failEnv := withEnv(map[string]string{"MY_TEST_SWITCH": "fail"})
	withoutCI := withUnset(unsetCIEnv()...)

	runCLI(t, repo, 0, []string{"run"}, passEnv, withoutCI)
	writeFile(t, filepath.Join(repo, "pkg/a/a.go"), "package a\n// impact edit\nfunc Val() int { return 1 }\n")
	first := runCLI(t, repo, 0, []string{"run"}, passEnv, withoutCI)
	if !strings.Contains(first.Stdout, "verified: impact:2/5") {
		t.Fatalf("fixture should seed unit proof: %s", first.Stdout)
	}
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, passEnv, withoutCI)
	failure := runCLI(t, repo, 1, []string{"run", "./pkg/a"}, failEnv, withoutCI)
	if !strings.Contains(failure.Stdout+failure.Stderr, "switch forced failure") {
		t.Fatalf("targeted execution did not observe expected test failure: %+v", failure)
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, failEnv, withoutCI)

	// The full tree and cache fingerprint have not changed since the failing
	// target. Bare Run must actually test again, not issue a new passing receipt.
	retry := runCLI(t, repo, 1, []string{"run"}, failEnv, withoutCI)
	if !strings.Contains(retry.Stdout+retry.Stderr, "switch forced failure") {
		t.Fatalf("bare run did not re-check the observed failure: %+v", retry)
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, failEnv, withoutCI)
}
