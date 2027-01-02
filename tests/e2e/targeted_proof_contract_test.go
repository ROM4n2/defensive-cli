package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func countLines(t *testing.T, path, want string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == want {
			count++
		}
	}
	return count
}

func TestTargetedGoProofReuseE2EContract(t *testing.T) {
	e2eParallel(t)
	counter := filepath.Join(t.TempDir(), "exec-count.txt")
	repo := initRepo(t, filepath.Join(t.TempDir(), "repo"))
	cfg := `
[tests]
command = ["go", "test", "./..."]

[tests.impact]
enabled = true
max_affected_ratio = 0.7

[tests.cache]
env_keys = ["DFS_E2E_COUNT_FILE"]
max_full_entries = 4
`
	files := map[string]string{
		"go.mod":     "module example.com/e2etp\n\ngo 1.24.0\n",
		".dfs.toml":  cfg,
		"pkg/a/a.go": "package a\nfunc V() int { return 1 }\n",
		"pkg/a/a_test.go": `package a
import (
	"os"
	"testing"
)
func TestA(t *testing.T) {
	if p := os.Getenv("DFS_E2E_COUNT_FILE"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("a\n")
			_ = f.Close()
		}
	}
	if V() != 1 { t.Fatal("bad") }
}
`,
		"pkg/b/b.go": "package b\nfunc V() int { return 2 }\n",
		"pkg/b/b_test.go": `package b
import (
	"os"
	"testing"
)
func TestB(t *testing.T) {
	if p := os.Getenv("DFS_E2E_COUNT_FILE"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("b\n")
			_ = f.Close()
		}
	}
	if V() != 2 { t.Fatal("bad") }
}
`,
		"pkg/c/c.go":      "package c\nfunc V() int { return 3 }\n",
		"pkg/c/c_test.go": "package c\nimport \"testing\"\nfunc TestC(t *testing.T) {}\n",
		"pkg/d/d.go":      "package d\nfunc V() int { return 4 }\n",
		"pkg/d/d_test.go": "package d\nimport \"testing\"\nfunc TestD(t *testing.T) {}\n",
		"pkg/e/e.go":      "package e\nfunc V() int { return 5 }\n",
		"pkg/e/e_test.go": "package e\nimport \"testing\"\nfunc TestE(t *testing.T) {}\n",
	}
	for rel, body := range files {
		writeFile(t, filepath.Join(repo, filepath.FromSlash(rel)), body)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed targeted proof e2e repo")

	env := []cliOption{withUnset(unsetCIEnv()...), withEnv(map[string]string{"DFS_E2E_COUNT_FILE": counter})}
	runCLI(t, repo, 0, []string{"run"}, env...)
	_ = os.Remove(counter)

	// Modify pkg/a and pkg/b.
	writeFile(t, filepath.Join(repo, "pkg/a/a.go"), "package a\n// change a\nfunc V() int { return 1 }\n")
	writeFile(t, filepath.Join(repo, "pkg/b/b.go"), "package b\n// change b\nfunc V() int { return 2 }\n")

	// Filtered and file targets must NOT save proof.
	fOut := runCLI(t, repo, 0, []string{"run", "./pkg/a", "--filter", "TestA"}, env...)
	if strings.Contains(fOut.Stdout, "proof saved") {
		t.Fatalf("filtered target must not save proof:\n%s", fOut.Stdout)
	}
	fileOut := runCLI(t, repo, 0, []string{"run", "./pkg/a/a_test.go"}, env...)
	if strings.Contains(fileOut.Stdout, "proof saved") {
		t.Fatalf("file target must not save proof:\n%s", fileOut.Stdout)
	}
	_ = os.Remove(counter)

	// Complete package target ./pkg/a saves 1 unit proof, still does NOT satisfy stop gate.
	tOut := runCLI(t, repo, 0, []string{"run", "./pkg/a"}, env...)
	requireContains(t, tOut.Stdout, "(proof saved: 1 unit)", "targeted proof saved notice")
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, env...)
	if countLines(t, counter, "a") != 1 {
		t.Fatalf("expected pkg/a executed once, got %d", countLines(t, counter, "a"))
	}

	// inspect --impact --json previews reuse for pkg/a and execute for pkg/b.
	insp := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"}, env...)
	requireContains(t, insp.Stdout, `"action": "reuse"`, "inspect previews reused unit")
	requireContains(t, insp.Stdout, `"reuse_count": 1`, "inspect reports reuse_count=1")
	requireContains(t, insp.Stdout, `"run_count": 1`, "inspect reports run_count=1")

	// Bare run executes only pkg/b, reuses pkg/a, reports ran=1, reused=1, and passes stop gate.
	bare := runCLI(t, repo, 0, []string{"run"}, env...)
	requireContains(t, bare.Stdout, "verified: impact:2/5 @ tree ", "bare impact scope")
	requireContains(t, bare.Stdout, "source=mixed", "mixed provenance")
	requireContains(t, bare.Stdout, "ran=1, reused=1", "explicit ran/reused counts")
	if gotA, gotB := countLines(t, counter, "a"), countLines(t, counter, "b"); gotA != 1 || gotB != 1 {
		t.Fatalf("expected a=1, b=1 total runs; got a=%d, b=%d", gotA, gotB)
	}
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, env...)
}

func TestGoFailurePhaseSNRDenoisingE2E(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "repo"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/e2efailsnr\n\ngo 1.24.0\n")
	for i := 0; i < 10; i++ {
		pkg := fmt.Sprintf("okpkg%02d", i)
		writeFile(t, filepath.Join(repo, pkg, "ok_test.go"),
			fmt.Sprintf("package %s\nimport \"testing\"\nfunc TestPass%02d(t *testing.T) {}\n", pkg, i))
	}
	writeFile(t, filepath.Join(repo, "broken", "broken_test.go"), `package broken
import "testing"
func TestBoom(t *testing.T) { t.Fatal("kaboom marker") }
`)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed failure snr repo")

	res := runCLI(t, repo, 1, []string{"run"}, withUnset(unsetCIEnv()...))
	requireContains(t, res.Stdout, "go: 1 failed, 10 ok (", "1-line failure count summary")
	requireContains(t, res.Stdout, "kaboom marker", "failing test output preserved")
	requireContains(t, res.Stdout, "TestBoom", "failing test name preserved")
	for _, banned := range []string{"okpkg00", "okpkg09", "TestPass00"} {
		if strings.Contains(res.Stdout, banned) {
			t.Fatalf("expected passing package noise %q suppressed in failure output:\n%s", banned, res.Stdout)
		}
	}
}
