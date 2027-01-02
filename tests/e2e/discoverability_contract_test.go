package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestZeroContextDiscoveryChain(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "discover-chain"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/discover\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, "ok_test.go"), "package discover\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")

	// 1. Top-level help points to subcommand --help and inspect --schema.
	topHelp := runCLI(t, repo, 0, []string{"--help"})
	requireContains(t, topHelp.Stdout, "inspect --schema", "top-level help lists inspect --schema")
	requireContains(t, topHelp.Stdout, "<command> --help", "top-level help points to subcommand help")

	// 2. Subcommand help returns dedicated guidance, not identical top-level output.
	runHelp := runCLI(t, repo, 0, []string{"run", "--help"})
	if runHelp.Stdout == topHelp.Stdout {
		t.Fatalf("run --help must return dedicated subcommand help")
	}
	requireContains(t, runHelp.Stdout, "inspect --schema", "run --help points to schema")

	// 3. inspect --schema works even with existing or invalid .dfs.toml.
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\nunknown_option = true\n")
	badRun := runCLI(t, repo, 1, []string{"run"})
	requireTwoLineBlock(t, badRun.Stderr)
	requireContains(t, badRun.Stderr, "inspect --schema", "unknown-key [NEXT] guides inspect --schema")

	schema := runCLI(t, repo, 0, []string{"inspect", "--schema"})
	for _, want := range []string{"[tests]", "[tests.scopes]", "[tests.impact]", "[tests.cache]", "[gate]", "[leak]"} {
		if !strings.Contains(schema.Stdout, want) {
			t.Fatalf("inspect --schema missing %q:\n%s", want, schema.Stdout)
		}
	}

	// 4. Existing .dfs.toml: inspect --toml prints an advisory proposal without modifying it (#149).
	tomlRes := runCLI(t, repo, 0, []string{"inspect", "--toml"})
	requireContains(t, tomlRes.Stdout, "Advisory proposal only", "existing config proposal includes advisory header")
	requireContains(t, tomlRes.Stdout, "inspect --schema", "existing config proposal guides inspect --schema")
	requireContains(t, tomlRes.Stdout, "[tests]", "existing config proposal includes [tests]")
	actual, err := os.ReadFile(filepath.Join(repo, ".dfs.toml"))
	if err != nil {
		t.Fatalf("read existing .dfs.toml: %v", err)
	}
	if string(actual) != "[tests]\nunknown_option = true\n" {
		t.Fatalf("existing .dfs.toml was modified: %q", string(actual))
	}
}
