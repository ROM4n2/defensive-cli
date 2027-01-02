package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRunFilterE2EContract(t *testing.T) {
	e2eParallel(t)
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.name", "E2E")
	runGit(t, repo, "config", "user.email", "e2e@example.com")

	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/filtere2e\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, "pkg/sample_test.go"), `package pkg
import (
	"os"
	"testing"
)
func TestPass(t *testing.T) {}
func TestFail(t *testing.T) {
	if os.Getenv("E2E_FILTER_FAIL") == "1" {
		t.Fatal("forced filter fail")
	}
}
`)
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = [\"go\", \"test\", \"-count=1\", \"./...\"]\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed filter e2e")
	// Introduce an uncommitted edit so Stop requires a matching receipt.
	writeFile(t, filepath.Join(repo, "pkg/note.txt"), "dirty\n")

	// 1. Targeted filtered run passes without issuing a receipt.
	p1 := runCLI(t, repo, 0, []string{"run", "./pkg", "--filter", "TestPass"})
	if !strings.Contains(p1.Stdout, "targeted pass (no stop-gate receipt)") {
		t.Fatalf("expected targeted pass output:\n%s", p1.Stdout)
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"})

	// 2. Filtering ./... still stays targeted (never signs full receipt).
	p2 := runCLI(t, repo, 0, []string{"run", "./...", "--filter", "TestPass"})
	if !strings.Contains(p2.Stdout, "targeted pass (no stop-gate receipt)") {
		t.Fatalf("filtered ./... must not sign full receipt:\n%s", p2.Stdout)
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"})

	// 3. Zero matching tests blocks (#104).
	runCLI(t, repo, 1, []string{"run", "./pkg", "--filter", "TestNoMatch"})

	// 4. Full pass signs receipt; failing filtered run revokes it (#103).
	runCLI(t, repo, 0, []string{"run"})
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"})
	runCLI(t, repo, 1, []string{"run", "./pkg", "--filter", "TestFail"}, withEnv(map[string]string{"E2E_FILTER_FAIL": "1"}))
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"})

	// 5. Native -run flag points user to --filter <pattern>.
	bad := runCLI(t, repo, 1, []string{"run", "./pkg", "-run", "TestPass"})
	if !strings.Contains(bad.Stderr, "unrecognized arguments: -run") || !strings.Contains(bad.Stderr, "--filter") {
		t.Fatalf("unexpected -run guidance:\n%s", bad.Stderr)
	}
}
