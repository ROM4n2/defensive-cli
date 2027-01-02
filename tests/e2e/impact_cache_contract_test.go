package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const e2eImpactTOML = `
[tests]
command = ["go", "test", "./..."]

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

func seedImpactE2ERepo(t *testing.T) string {
	t.Helper()
	repo := initRepo(t, filepath.Join(t.TempDir(), "repo"))
	files := map[string]string{
		"go.mod":     "module example.com/e2eimp\n\ngo 1.24.0\n",
		".dfs.toml":  e2eImpactTOML,
		"pkg/a/a.go": "package a\nfunc Val() int { return 1 }\n",
		"pkg/a/a_test.go": `package a
import (
	"os"
	"testing"
)
func TestA(t *testing.T) {
	if os.Getenv("MY_TEST_SWITCH") == "fail" {
		t.Fatal("switch forced failure")
	}
	if Val() != 1 { t.Fatal("bad") }
}
`,
		"pkg/b/b.go":          "package b\nfunc Val() int { return 2 }\n",
		"pkg/b/b_test.go":     "package b\nimport \"testing\"\nfunc TestB(t *testing.T) { if Val() != 2 { t.Fatal(\"bad\") } }\n",
		"pkg/c/c.go":          "package c\nfunc Val() int { return 3 }\n",
		"pkg/c/c_test.go":     "package c\nimport \"testing\"\nfunc TestC(t *testing.T) { if Val() != 3 { t.Fatal(\"bad\") } }\n",
		"pkg/d/d.go":          "package d\nfunc Val() int { return 4 }\n",
		"pkg/d/d_test.go":     "package d\nimport \"testing\"\nfunc TestD(t *testing.T) { if Val() != 4 { t.Fatal(\"bad\") } }\n",
		"pkg/e2e/e2e_test.go": "package e2e\nimport \"testing\"\nfunc TestE2E(t *testing.T) {}\n",
	}
	for rel, body := range files {
		writeFile(t, filepath.Join(repo, filepath.FromSlash(rel)), body)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed impact repo")
	return repo
}

func unsetCIEnv() []string {
	return []string{"CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"}
}

func TestImpactCacheE2ELifecycleAndReceiptDisclosure(t *testing.T) {
	e2eParallel(t)
	repo := seedImpactE2ERepo(t)

	// 1. Cold run falls back to full all with [NOTE].
	cold := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(cold.Stdout, "[NOTE] impact fallback to full suite:") || !strings.Contains(cold.Stdout, "verified: all @ tree ") || !strings.Contains(cold.Stdout, "source=executed") {
		t.Fatalf("unexpected cold output:\n%s", cold.Stdout)
	}

	// 2. Edit production pkg/a/a.go -> impact selects pkg/a + e2e trigger (2/5).
	writeFile(t, filepath.Join(repo, "pkg/a/a.go"), "package a\n// edit 1\nfunc Val() int { return 1 }\n")
	imp1 := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(imp1.Stdout, "verified: impact:2/5 @ tree ") || !strings.Contains(imp1.Stdout, "source=executed") {
		t.Fatalf("unexpected first impact output:\n%s", imp1.Stdout)
	}

	// Stop gate accepts impact receipt.
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...))

	// Receipt text shows full provenance breakdown.
	textRec := runCLI(t, repo, 0, []string{"receipt"}, withUnset(unsetCIEnv()...))
	for _, want := range []string{"scope=impact:2/5", "runner=go", "source=executed", "baseline:", "impact: ran=2 reused=0 total=5", "impact_triggers: e2e-edge"} {
		if !strings.Contains(textRec.Stdout, want) {
			t.Errorf("receipt text missing %q:\n%s", want, textRec.Stdout)
		}
	}

	// Receipt markdown omits raw unit/trigger names.
	mdRec := runCLI(t, repo, 0, []string{"receipt", "--format", "markdown"}, withUnset(unsetCIEnv()...))
	for _, want := range []string{"impact (impact:2/5)", "baseline tree", "ran=2 reused=0 total=5", "names omitted"} {
		if !strings.Contains(mdRec.Stdout, want) {
			t.Errorf("receipt markdown missing %q:\n%s", want, mdRec.Stdout)
		}
	}
	for _, forbidden := range []string{"example.com/e2eimp/pkg/a", "e2e-edge"} {
		if strings.Contains(mdRec.Stdout, forbidden) {
			t.Errorf("receipt markdown leaked %q:\n%s", forbidden, mdRec.Stdout)
		}
	}

	// 3. Edit independent pkg/b/b.go -> reuses pkg/a, runs pkg/b + non-cacheable e2e trigger -> source=mixed.
	writeFile(t, filepath.Join(repo, "pkg/b/b.go"), "package b\n// edit 2\nfunc Val() int { return 2 }\n")
	imp2 := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(imp2.Stdout, "verified: impact:3/5 @ tree ") || !strings.Contains(imp2.Stdout, "source=mixed") || !strings.Contains(imp2.Stdout, "reused=1") {
		t.Fatalf("unexpected second impact output:\n%s", imp2.Stdout)
	}
}

func TestImpactCacheE2EBranchSwitchNoiseFailureAndCorruptCache(t *testing.T) {
	e2eParallel(t)
	repo := seedImpactE2ERepo(t)
	// This fixture's tested environment input is MY_TEST_SWITCH; opt into it
	// explicitly instead of globally assuming terminal variables are noise.
	writeFile(t, filepath.Join(repo, ".dfs.toml"), e2eImpactTOML+"\nenv_keys = [\"MY_TEST_SWITCH\"]\n")
	runGit(t, repo, "add", ".dfs.toml")
	runGit(t, repo, "commit", "-qm", "declare reviewed test environment inputs")
	gitDir := strings.TrimSpace(runGit(t, repo, "rev-parse", "--absolute-git-dir").Stdout)

	// Record baseline on tree1 (main).
	runCLI(t, repo, 0, []string{"run"},
		withUnset(unsetCIEnv()...),
		withEnv(map[string]string{"WT_SESSION": "s1", "SHLVL": "1", "MY_TEST_SWITCH": ""}))

	// Switch to branch with a change and verify tree2.
	runGit(t, repo, "checkout", "-qb", "alt")
	writeFile(t, filepath.Join(repo, "pkg/c/c.go"), "package c\n// branch edit\nfunc Val() int { return 3 }\n")
	runGit(t, repo, "add", "pkg/c/c.go")
	runGit(t, repo, "commit", "-qm", "alt edit")
	runCLI(t, repo, 0, []string{"run"},
		withUnset(unsetCIEnv()...),
		withEnv(map[string]string{"WT_SESSION": "s2", "SHLVL": "4", "MY_TEST_SWITCH": ""}))

	// Switch back to main with different terminal noise -> hits FullEntries LRU!
	runGit(t, repo, "checkout", "-q", "main")
	reused := runCLI(t, repo, 0, []string{"run"},
		withUnset(unsetCIEnv()...),
		withEnv(map[string]string{"WT_SESSION": "s9", "SHLVL": "12", "MY_TEST_SWITCH": ""}))
	if !strings.Contains(reused.Stdout, "reused: all @ tree ") {
		t.Fatalf("expected multi-tree full cache hit across terminal noise:\n%s", reused.Stdout)
	}

	// Declared test env switch misses cache, fails, revokes receipt, records last_failed_units.
	failed := runCLI(t, repo, 1, []string{"run"},
		withUnset(unsetCIEnv()...),
		withEnv(map[string]string{"WT_SESSION": "s9", "SHLVL": "12", "MY_TEST_SWITCH": "fail"}))
	if !strings.Contains(failed.Stderr, "[BLOCK]") {
		t.Fatalf("expected [BLOCK] on test failure:\n%s", failed.Stderr)
	}
	// Stop must now block because receipt was revoked (#103).
	writeFile(t, filepath.Join(repo, "pkg/d/d.go"), "package d\n// dirty\nfunc Val() int { return 4 }\n")
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...))

	// Corrupt baseline & unit cache -> must fail closed to full all with [NOTE].
	if err := os.WriteFile(filepath.Join(gitDir, "dfs-impact-baseline.json"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "dfs-unit-cache.json"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	recovered := runCLI(t, repo, 0, []string{"run"},
		withUnset(unsetCIEnv()...),
		withEnv(map[string]string{"MY_TEST_SWITCH": ""}))
	if !strings.Contains(recovered.Stdout, "[NOTE] impact fallback to full suite:") || !strings.Contains(recovered.Stdout, "verified: all @ tree ") {
		t.Fatalf("corrupt caches must fail closed to full all:\n%s", recovered.Stdout)
	}
}
