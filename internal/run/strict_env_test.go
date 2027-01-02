package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initStrictEnvGoRepo(t *testing.T, tomlBody string) string {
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
	runGit("config", "user.name", "Strict Env Test")
	runGit("config", "user.email", "strict@example.invalid")
	runGit("config", "commit.gpgsign", "false")

	files := map[string]string{
		"go.mod":     "module example.com/strictenv\n\ngo 1.24.0\n",
		".dfs.toml":  tomlBody,
		"pkg/a/a.go": "package a\nfunc Val() int { return 1 }\n",
		"pkg/a/a_test.go": `package a
import (
	"os"
	"testing"
)
func TestStrictA(t *testing.T) {
	if v := os.Getenv("UNDECLARED_NOISE"); v != "" {
		t.Fatalf("undeclared noise leaked into test subprocess: %q", v)
	}
	if v := os.Getenv("ANTIGRAVITY_SESSION"); v != "" {
		t.Fatalf("agent_harness var leaked into test subprocess: %q", v)
	}
	if os.Getenv("DECLARED_SWITCH") == "fail" {
		t.Fatal("declared switch forced failure")
	}
	if Val() != 1 {
		t.Fatal("unexpected value")
	}
}
`,
		"pkg/b/b.go": "package b\nfunc Val() int { return 2 }\n",
		"pkg/b/b_test.go": `package b
import "testing"
func TestB(t *testing.T) {
	if Val() != 2 {
		t.Fatal("bad")
	}
}
`,
	}
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", "-A")
	runGit("commit", "-qm", "seed")
	return repo
}

func TestStrictEnvParityCrossSessionHitAndInvalidation(t *testing.T) {
	clearImpactTestCIEnv(t)
	repo := initStrictEnvGoRepo(t, `
[tests]
command = ["go", "test", "./..."]

[tests.cache]
strict_env = true
env_keys = ["DECLARED_SWITCH"]
`)

	// Run 1: passes because strict_env strips UNDECLARED_NOISE and ANTIGRAVITY_SESSION.
	t.Setenv("ANTIGRAVITY_SESSION", "s1")
	t.Setenv("UNDECLARED_NOISE", "v1")
	t.Setenv("DECLARED_SWITCH", "ok")
	r1 := Run(Options{Context: context.Background(), ExplicitCwd: repo})
	if r1.ExitCode != 0 || r1.Kind != KindVerified {
		t.Fatalf("run 1 failed: exit=%d kind=%v reason=%q tail=%s", r1.ExitCode, r1.Kind, r1.Reason, r1.Tail)
	}

	// Run 2: different agent harness & undeclared noise -> cross-session LRU reuse!
	t.Setenv("ANTIGRAVITY_SESSION", "s2")
	t.Setenv("UNDECLARED_NOISE", "v2")
	r2 := Run(Options{Context: context.Background(), ExplicitCwd: repo})
	if r2.ExitCode != 0 || r2.Kind != KindReused {
		t.Fatalf("run 2 expected reuse across session noise, got exit=%d kind=%v notice=%q reason=%q", r2.ExitCode, r2.Kind, r2.Notice, r2.Reason)
	}

	// inspect --impact --json also reports reuse_full under new session noise.
	t.Setenv("ANTIGRAVITY_SESSION", "s3")
	t.Setenv("UNDECLARED_NOISE", "v3")
	previewReuse := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if previewReuse.Decision != "reuse_full" {
		t.Fatalf("expected reuse_full preview under strict_env, got %+v", previewReuse)
	}

	// Edit one package + mutate session noise -> impact selection (not full fallback).
	if err := os.WriteFile(filepath.Join(repo, "pkg", "b", "b.go"), []byte("package b\nfunc Val() int { return 2 + 0 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_SESSION", "s4")
	t.Setenv("UNDECLARED_NOISE", "v4")
	previewImpact := decodeImpactJSON(t, InspectImpactJSON(Options{ExplicitCwd: repo}))
	if previewImpact.Decision != "impact" || previewImpact.SelectedCount != 1 {
		t.Fatalf("expected impact(1) preview under strict_env, got %+v", previewImpact)
	}
	r3 := Run(Options{Context: context.Background(), ExplicitCwd: repo})
	if r3.ExitCode != 0 || !strings.HasPrefix(r3.Scope, "impact:1/") {
		t.Fatalf("expected impact:1/N run under strict_env, got exit=%d scope=%q notice=%q reason=%q", r3.ExitCode, r3.Scope, r3.Notice, r3.Reason)
	}

	// Declared switch changes to fail -> must miss cache and fail (#103).
	t.Setenv("DECLARED_SWITCH", "fail")
	r4 := Run(Options{Context: context.Background(), ExplicitCwd: repo})
	if r4.ExitCode != 1 || !strings.Contains(r4.Tail, "declared switch forced failure") {
		t.Fatalf("declared switch failure must bust cache and fail, got exit=%d reason=%q tail=%s", r4.ExitCode, r4.Reason, r4.Tail)
	}
}
