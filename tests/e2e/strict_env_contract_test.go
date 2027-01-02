package e2e

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStrictEnvContract(t *testing.T) {
	e2eParallel(t)
	baseOpts := []cliOption{withEnv(goHermeticEnv()), withUnset(unsetCIEnv()...), withTimeout(180 * time.Second)}

	t.Run("schema advertises strict_env", func(t *testing.T) {
		res := runCLI(t, t.TempDir(), 0, []string{"inspect", "--schema"}, baseOpts...)
		requireContains(t, res.Stdout, "strict_env", "schema documents strict_env")
	})

	t.Run("stabilizes cross-session runs and strips undeclared env", func(t *testing.T) {
		repo := initRepo(t, filepath.Join(t.TempDir(), "strict-env-e2e"))
		writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/stricte2e\n\ngo 1.26\n")
		writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[tests.cache]
strict_env = true
`)
		writeFile(t, filepath.Join(repo, "app.go"), "package stricte2e\nfunc OK() bool { return true }\n")
		writeFile(t, filepath.Join(repo, "app_test.go"), `package stricte2e
import (
	"os"
	"testing"
)
func TestStrict(t *testing.T) {
	for _, k := range []string{"ANTIGRAVITY_SESSION", "CLAUDE_TEST", "WT_SESSION", "OTHER_NOISE"} {
		if v := os.Getenv(k); v != "" {
			t.Fatalf("%s leaked: %q", k, v)
		}
	}
	if !OK() {
		t.Fatal("bad")
	}
}
`)
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "seed")

		mergeEnv := func(base, extra map[string]string) map[string]string {
			out := make(map[string]string, len(base)+len(extra))
			for k, v := range base {
				out[k] = v
			}
			for k, v := range extra {
				out[k] = v
			}
			return out
		}
		sess1 := mergeEnv(goHermeticEnv(), map[string]string{"ANTIGRAVITY_SESSION": "s1", "CLAUDE_TEST": "c1", "WT_SESSION": "w1", "OTHER_NOISE": "n1"})
		sess2 := mergeEnv(goHermeticEnv(), map[string]string{"ANTIGRAVITY_SESSION": "s2", "CLAUDE_TEST": "c2", "WT_SESSION": "w2", "OTHER_NOISE": "n2"})

		r1 := runCLI(t, repo, 0, []string{"run"}, withEnv(sess1), withUnset(unsetCIEnv()...), withTimeout(180*time.Second))
		requireContains(t, r1.Stdout, "verified: all @ tree ", "first run passes with stripped noise")

		imp := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"}, withEnv(sess2), withUnset(unsetCIEnv()...), withTimeout(180*time.Second))
		var parsed struct {
			Decision string `json:"decision"`
		}
		if err := json.Unmarshal([]byte(imp.Stdout), &parsed); err != nil {
			t.Fatalf("invalid impact JSON: %v\n%s", err, imp.Stdout)
		}
		if parsed.Decision != "reuse_full" {
			t.Fatalf("expected reuse_full across mutated session env, got %+v", parsed)
		}

		r2 := runCLI(t, repo, 0, []string{"run"}, withEnv(sess2), withUnset(unsetCIEnv()...), withTimeout(180*time.Second))
		if !strings.Contains(r2.Stdout, "reused") && !strings.Contains(r2.Stdout, "reuse") {
			t.Fatalf("expected cross-session reuse under strict_env, got:\n%s", r2.Stdout)
		}
	})

	t.Run("undeclared env dependency fails loudly until declared in env_keys", func(t *testing.T) {
		repo := initRepo(t, filepath.Join(t.TempDir(), "strict-env-fail-loud"))
		writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/strictloud\n\ngo 1.26\n")
		writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[tests.cache]
strict_env = true
`)
		writeFile(t, filepath.Join(repo, "app_test.go"), `package strictloud
import (
	"os"
	"testing"
)
func TestNeedsDeclaredVar(t *testing.T) {
	if os.Getenv("REQUIRED_APP_FLAG") != "yes" {
		t.Fatal("REQUIRED_APP_FLAG missing")
	}
}
`)
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "seed")

		envWithFlag := goHermeticEnv()
		envWithFlag["REQUIRED_APP_FLAG"] = "yes"
		blocked := runCLI(t, repo, 1, []string{"run"}, withEnv(envWithFlag), withUnset(unsetCIEnv()...), withTimeout(180*time.Second))
		requireContains(t, blocked.Stdout+blocked.Stderr, "REQUIRED_APP_FLAG missing", "undeclared var must fail loudly")

		writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[tests.cache]
strict_env = true
env_keys = ["REQUIRED_APP_FLAG"]
`)
		passed := runCLI(t, repo, 0, []string{"run"}, withEnv(envWithFlag), withUnset(unsetCIEnv()...), withTimeout(180*time.Second))
		requireContains(t, passed.Stdout, "verified: all @ tree ", "declared var passes under strict_env")
	})
}
