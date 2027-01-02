package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
)

func TestInspectExecutableNeverRunsProjectCommands(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, t.TempDir())
	writeFile(t, filepath.Join(repo, "package.json"), `{"scripts":{"test":"node --test"}}`)
	// A test file would create evidence if the proposed runner executed it.
	writeFile(t, filepath.Join(repo, "run.test.js"), `require("node:fs").writeFileSync("unexpected-runner-output", "ran")`)
	before := runGit(t, repo, "status", "--porcelain").Stdout
	res := runCLI(t, repo, 0, []string{"inspect", "--toml"})
	requireContains(t, res.Stdout, "[tests]", "TOML proposal")
	requireContains(t, res.Stdout, "npm", "npm entrypoint")
	for _, name := range []string{config.ConfigFileName, "unexpected-runner-output", ".git/dfs-state.json", ".git/dfs-run-progress.json"} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(name))); !os.IsNotExist(err) {
			t.Fatalf("unexpected inspection side effect: %s", name)
		}
	}
	if after := runGit(t, repo, "status", "--porcelain").Stdout; after != before {
		t.Fatalf("inspection changed worktree: %q to %q", before, after)
	}
}
