package e2e

import (
	"strings"
	"testing"
)

func TestImpactFreshCLIReallyRunsFullSuite(t *testing.T) {
	e2eParallel(t)
	repo := seedImpactE2ERepo(t)
	env := withUnset(unsetCIEnv()...)
	first := runCLI(t, repo, 0, []string{"run"}, env)
	if !strings.Contains(first.Stdout, "source=executed") || strings.Contains(first.Stdout, "(cached)") {
		t.Fatalf("cold baseline must be actually executed:\n%s", first.Stdout)
	}
	// A normal same-tree run still uses the trusted DFS cache.
	hit := runCLI(t, repo, 0, []string{"run"}, env)
	if !strings.Contains(hit.Stdout, "reused: all @ tree") {
		t.Fatalf("ordinary same-tree reuse was lost:\n%s", hit.Stdout)
	}
	for i := 0; i < 2; i++ {
		fresh := runCLI(t, repo, 0, []string{"run", "--fresh"}, env)
		if !strings.Contains(fresh.Stdout, "source=executed") || strings.Contains(fresh.Stdout, "(cached)") || !strings.Contains(fresh.Stdout, "verified: all @ tree") {
			t.Fatalf("fresh run %d skipped native work:\n%s", i+1, fresh.Stdout)
		}
	}
}
