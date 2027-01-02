package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestImpactCacheableTriggerBindsTrackedTree(t *testing.T) {
	e2eParallel(t)
	repo := seedImpactE2ERepo(t)
	config := strings.Replace(e2eImpactTOML, "packages = [\"./pkg/e2e\"]", "packages = [\"./pkg/e2e\"]\ncacheable = true", 1)
	writeFile(t, filepath.Join(repo, ".dfs.toml"), config)
	// The explicit trigger describes a real non-import dependency. The Go
	// graph for pkg/e2e cannot discover that it reads pkg/a's source file.
	writeFile(t, filepath.Join(repo, "pkg/e2e/e2e_test.go"), `package e2e
import (
	"os"
	"strings"
	"testing"
)
func TestDeclaredSourceInput(t *testing.T) {
	src, err := os.ReadFile("../a/a.go")
	if err != nil { t.Fatal(err) }
	if strings.Contains(string(src), "bad marker") { t.Fatal("declared source input is invalid") }
}
`)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "declare cacheable cross-package input")

	// Establish the all baseline, then a passing impact proof.
	runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	writeFile(t, filepath.Join(repo, "pkg/a/a.go"), "package a\n// good marker\nfunc Val() int { return 1 }\n")
	first := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(first.Stdout, "verified: impact:2/5") || !strings.Contains(first.Stdout, "source=executed") {
		t.Fatalf("expected real execution of both affected units:\n%s", first.Stdout)
	}

	// An independent production change keeps the native pkg/a cache usable,
	// but a new tree conservatively rechecks the explicit trigger's target.
	writeFile(t, filepath.Join(repo, "pkg/b/b.go"), "package b\n// edit\nfunc Val() int { return 2 }\n")
	mixed := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(mixed.Stdout, "source=mixed") || !strings.Contains(mixed.Stdout, "reused=1") {
		t.Errorf("native cache must remain usable without reusing the trigger target across trees:\n%s", mixed.Stdout)
	}

	// Exact-tree repetition can still reuse all three positive unit proofs.
	same := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(same.Stdout, "reused: impact:3/5") || !strings.Contains(same.Stdout, "reused=3") {
		t.Errorf("exact-tree trigger proof should remain reusable:\n%s", same.Stdout)
	}

	// Change only the explicitly declared input so the old trigger proof is
	// no longer valid. pkg/a's own unit still passes; pkg/e2e must run and fail.
	writeFile(t, filepath.Join(repo, "pkg/a/a.go"), "package a\n// bad marker\nfunc Val() int { return 1 }\n")
	failed := runCLI(t, repo, 1, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(failed.Stderr, "[BLOCK]") || !strings.Contains(failed.Stdout+failed.Stderr, "declared source input is invalid") {
		t.Fatalf("expected failure from the non-import dependency:\nstdout=%s\nstderr=%s", failed.Stdout, failed.Stderr)
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...))
}
