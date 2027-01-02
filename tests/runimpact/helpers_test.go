package runimpact

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

func clearScopedCIEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"} {
		t.Setenv(key, "")
	}
}

func scopedWrite(t *testing.T, repo, rel, body string) {
	t.Helper()
	path := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func impactGitDir(t *testing.T, repo string) string {
	t.Helper()
	dir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("git dir failed")
	}
	return dir
}

func initImpactRunRepo(t *testing.T, tomlBody string) string {
	t.Helper()
	repo := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+cfg)
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Impact Test")
	runGit("config", "user.email", "impact@example.invalid")
	runGit("config", "commit.gpgsign", "false")

	files := map[string]string{
		"go.mod":     "module example.com/imp\n\ngo 1.24.0\n",
		".dfs.toml":  tomlBody,
		"pkg/a/a.go": "package a\nfunc Val() int { return 1 }\n",
		"pkg/a/a_test.go": `package a
import (
	"os"
	"testing"
)
func TestA(t *testing.T) {
	if os.Getenv("MY_TEST_SWITCH") == "fail" {
		t.Fatal("switch failed")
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
		"docs/readme.md":      "# docs\n",
	}
	for rel, body := range files {
		scopedWrite(t, repo, rel, body)
	}
	runGit("add", "-A")
	runGit("commit", "-qm", "seed")
	return repo
}

const impactTestTOML = `
[tests]
command = ["go", "test", "./..."]

[tests.scopes]
allow_no_tests = true
no_test_paths = ["docs/**"]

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
