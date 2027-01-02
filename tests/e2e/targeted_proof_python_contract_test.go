package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTargetedPytestProofReuseE2EContract(t *testing.T) {
	e2eParallel(t)
	repo, modePath := seedPythonE2ERepo(t)
	gitDir := strings.TrimSpace(runGit(t, repo, "rev-parse", "--absolute-git-dir").Stdout)
	env := []cliOption{withUnset(unsetCIEnv()...)}
	setMode := func(mode string) {
		t.Helper()
		writeFile(t, modePath, mode)
	}

	// 1. Cold full baseline.
	runCLI(t, repo, 0, []string{"run"}, env...)

	// 2. Modify math.py and text.py (2/4 testable files affected).
	writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b + 0\n")
	writeFile(t, filepath.Join(repo, "src/app/text.py"), "def upper(s):\n    return s.upper() + ''\n")

	// 3. --filter saves 0 proofs.
	fOut := runCLI(t, repo, 0, []string{"run", "tests/sub/test_math.py", "--filter", "test_add"}, env...)
	if strings.Contains(fOut.Stdout, "proof saved") {
		t.Fatalf("--filter must not save proof:\n%s", fOut.Stdout)
	}

	// 4. Skipped-only saves 0 proofs.
	setMode("skipped")
	sOut := runCLI(t, repo, 0, []string{"run", "tests/sub/test_math.py"}, env...)
	if strings.Contains(sOut.Stdout, "proof saved") {
		t.Fatalf("skipped-only must not save proof:\n%s", sOut.Stdout)
	}
	setMode("")

	// 5. Targeted pytest file saves 1 proof and does NOT pass Stop gate.
	tOut := runCLI(t, repo, 0, []string{"run", "tests/sub/test_math.py"}, env...)
	requireContains(t, tOut.Stdout, "(proof saved: 1 unit)", "pytest targeted proof saved")
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, env...)

	// 6. inspect --impact --json previews reuse=1, run=1.
	insp := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"}, env...)
	requireContains(t, insp.Stdout, `"action": "reuse"`, "inspect previews pytest reuse")
	requireContains(t, insp.Stdout, `"reuse_count": 1`, "inspect reports reuse_count=1")
	requireContains(t, insp.Stdout, `"run_count": 1`, "inspect reports run_count=1")

	// 7. Bare run mixes reused math proof + executed text test and passes Stop gate.
	bare := runCLI(t, repo, 0, []string{"run"}, env...)
	requireContains(t, bare.Stdout, "verified: impact:2/4 @ tree ", "bare pytest impact scope")
	requireContains(t, bare.Stdout, "source=mixed", "mixed provenance")
	requireContains(t, bare.Stdout, "ran=1, reused=1", "explicit ran/reused counts")
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, env...)

	// 8. Mid-run edit blocks and saves 0 proofs.
	writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b + 1\n")
	setMode("dirty")
	dirty := runCLI(t, repo, 1, []string{"run", "tests/sub/test_math.py"}, env...)
	setMode("")
	requireContains(t, dirty.Stderr, "worktree changed", "mid-run edit blocks")
	_ = os.Remove(filepath.Join(repo, "midrun-dirty.txt"))

	// 9. Targeted failure invalidates cache & Stop blocks (#103).
	setMode("fail")
	runCLI(t, repo, 1, []string{"run", "tests/sub/test_math.py"}, env...)
	setMode("")
	if _, err := os.Stat(filepath.Join(gitDir, "dfs-scope-invalidated")); err != nil {
		t.Fatalf("expected dfs-scope-invalidated after targeted pytest failure: %v", err)
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, env...)
}
