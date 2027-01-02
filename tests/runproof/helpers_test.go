package runproof

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func initTargetedProofRepo(t *testing.T, extraFiles map[string]string, tomlBody string) string {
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
	runGit("config", "user.name", "Targeted Proof Test")
	runGit("config", "user.email", "tp@example.invalid")
	runGit("config", "commit.gpgsign", "false")

	files := map[string]string{
		"go.mod":         "module example.com/tp\n\ngo 1.24.0\n",
		"pkg/dep/dep.go": "package dep\nfunc Base() int { return 10 }\n",
		"pkg/dep/dep_test.go": `package dep
import (
	"testing"
	_ "example.com/tp/pkg/extra"
)
func TestDep(t *testing.T) {
	if Base() != 10 { t.Fatal("bad") }
}
`,
		"pkg/extra/extra.go":      "package extra\nfunc Zero() int { return 0 }\n",
		"pkg/extra/extra_test.go": "package extra\nimport \"testing\"\nfunc TestExtra(t *testing.T) {}\n",
		"pkg/a/a.go":              "package a\nimport \"example.com/tp/pkg/dep\"\nfunc Val() int { return dep.Base() + 1 }\n",
		"pkg/a/a_test.go": `package a
import (
	"os"
	"testing"
)
func TestA(t *testing.T) {
	if p := os.Getenv("DFS_COUNT_FILE"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("a\n")
			_ = f.Close()
		}
	}
	if os.Getenv("MY_TEST_SWITCH") == "fail" {
		t.Fatal("forced failure")
	}
	if Val() != 11 { t.Fatal("bad") }
}
`,
		"pkg/b/b.go": "package b\nimport \"example.com/tp/pkg/dep\"\nfunc Val() int { return dep.Base() + 2 }\n",
		"pkg/b/b_test.go": `package b
import (
	"os"
	"testing"
)
func TestB(t *testing.T) {
	if p := os.Getenv("DFS_COUNT_FILE"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("b\n")
			_ = f.Close()
		}
	}
	if Val() != 12 { t.Fatal("bad") }
}
`,
		"pkg/c/c.go":      "package c\nfunc Val() int { return 3 }\n",
		"pkg/c/c_test.go": "package c\nimport \"testing\"\nfunc TestC(t *testing.T) {}\n",
		"pkg/d/d.go":      "package d\nfunc Val() int { return 4 }\n",
		"pkg/d/d_test.go": "package d\nimport \"testing\"\nfunc TestD(t *testing.T) {}\n",
	}
	if tomlBody != "" {
		files[".dfs.toml"] = tomlBody
	}
	for k, v := range extraFiles {
		files[k] = v
	}
	for rel, body := range files {
		scopedWrite(t, repo, rel, body)
	}
	runGit("add", "-A")
	runGit("commit", "-qm", "seed targeted proof repo")
	return repo
}

func countLinesIn(t *testing.T, path, target string) int {
	t.Helper()
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == target {
			n++
		}
	}
	return n
}

func strPtr(s string) *string { return &s }

const targetedReviewedTOML = `
[tests]
command = ["go", "test", "./..."]

[tests.impact]
enabled = true
max_affected_ratio = 0.7

[tests.cache]
env_keys = ["MY_TEST_SWITCH", "DFS_COUNT_FILE"]
max_full_entries = 4
`
