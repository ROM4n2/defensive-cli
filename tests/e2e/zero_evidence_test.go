package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestZeroGoEvidenceCannotSignReceipt(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "go zero evidence"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/zero\ngo 1.22\n")
	writeFile(t, filepath.Join(repo, "skip_test.go"), `package zero
import "testing"
func TestSkipped(t *testing.T) { t.Skip("deliberately skipped") }
func TestFailure(t *testing.T) { t.Fatal("real failure") }
`)
	writeFile(t, filepath.Join(repo, "empty", "empty.go"), "package empty\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "seed Go zero evidence")
	opts := []cliOption{withEnv(goHermeticEnv()), withUnset("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"), withTimeout(180 * time.Second)}
	receipt := filepath.Join(repo, ".git", "dfs-state.json")
	for _, tc := range []struct {
		name, config string
		args         []string
	}{
		{"filtered", "command = [\"go\", \"test\", \"-count=1\", \"-run\", \"^TestMissing$\", \"./...\"]", []string{"run"}},
		{"skipped", "command = [\"go\", \"test\", \"-count=1\", \"-run\", \"^TestSkipped$\", \"./...\"]", []string{"run"}},
		{"targeted", "command = [\"go\", \"test\", \"-run\", \"^TestMissing$\", \"./...\"]", []string{"run", "."}},
		{"acceptance", "acceptance_command = [\"go\", \"test\", \"-run\", \"^TestMissing$\", \"./...\"]", []string{"run", "--acceptance"}},
		{"resume", "command = [\"go\", \"test\", \"-run\", \"^TestMissing$\", \"./...\"]\nresume = true", []string{"run"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\n"+tc.config+"\n")
			runGit(t, repo, "add", ".dfs.toml")
			runGit(t, repo, "commit", "-m", "configure zero evidence case")
			writeFile(t, filepath.Join(repo, "dirty.txt"), "unverified input\n")
			out := runCLI(t, repo, 1, tc.args, opts...)
			requireTwoLineBlock(t, out.Stderr)
			requireContains(t, out.Stderr, "zero test cases executed", "zero Go evidence")
			if _, err := os.Stat(receipt); !os.IsNotExist(err) {
				t.Fatalf("zero run created a receipt: %v", err)
			}
			runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, opts...)
			if err := os.Remove(receipt); err != nil {
				t.Fatal(err)
			}
		})
	}
	// Opt-in fresh full-suite reuse must not record an all-skipped run.
	writeFile(t, filepath.Join(repo, "skip_test.go"), `package zero
import "testing"
func TestSkipped(t *testing.T) { t.Log("--- PASS: TestFake"); t.Skip("skip") }
`)
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\nreuse_full = true\n")
	runGit(t, repo, "add", ".dfs.toml", "skip_test.go")
	runGit(t, repo, "commit", "-m", "enable reuse for skipped suite")
	out := runCLI(t, repo, 1, []string{"run", "--fresh"}, opts...)
	requireTwoLineBlock(t, out.Stderr)
	requireContains(t, out.Stderr, "zero test cases executed", "reuse zero Go evidence")
	for _, path := range []string{receipt, filepath.Join(repo, ".git", "dfs-run-last-pass.json")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("zero run persisted proof: %v", err)
		}
	}
	// A mixed package set is valid when a real test passes.
	writeGoTest(t, filepath.Join(repo, "skip_test.go"), "zero", "")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `[tests]
command = ["go", "test", "./..."]
[tests.scopes]
[[tests.scopes.rules]]
name = "empty"
paths = ["empty/**"]
command = ["go", "test", "./empty/..."]
`)
	runGit(t, repo, "add", ".dfs.toml", "skip_test.go")
	runGit(t, repo, "commit", "-m", "enable real passing test")
	out = runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, out.Stdout, "verified: all", "mixed packages positive evidence")
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, opts...)
	baseline := string(readFile(t, receipt))
	writeFile(t, filepath.Join(repo, "empty", "empty.go"), "package empty\nconst Value = 1\n")
	scoped := runCLI(t, repo, 1, []string{"run"}, opts...)
	requireTwoLineBlock(t, scoped.Stderr)
	requireContains(t, scoped.Stderr, "zero test cases executed", "scope zero Go evidence")
	if string(readFile(t, receipt)) != baseline {
		t.Fatal("scoped zero run replaced prior baseline")
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, opts...)
}

func TestZeroNodeEvidenceCannotSignReceipt(t *testing.T) {
	e2eParallel(t)
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node runtime is unavailable; engine summary unit tests still run")
	}
	repo := initRepo(t, filepath.Join(t.TempDir(), "node zero evidence"))
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = [\"node\", \"--test\"]\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "seed Node zero evidence")
	writeFile(t, filepath.Join(repo, "dirty.txt"), "working change\n")
	for _, source := range []string{"", "const {test}=require('node:test');test('skipped',{skip:true},()=>{});\n"} {
		if source != "" {
			writeFile(t, filepath.Join(repo, "example.test.cjs"), source)
		}
		out := runCLI(t, repo, 1, []string{"run"})
		requireTwoLineBlock(t, out.Stderr)
		requireContains(t, out.Stderr, "zero test cases executed", "zero Node evidence")
		if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-state.json")); !os.IsNotExist(err) {
			t.Fatalf("zero Node run created receipt: %v", err)
		}
	}
	writeFile(t, filepath.Join(repo, "example.test.cjs"), "const {test}=require('node:test');test('real',()=>{});\n")
	runCLI(t, repo, 0, []string{"run"})
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"})
}
