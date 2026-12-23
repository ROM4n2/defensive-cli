package run

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/storage"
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

func scopedGit(t *testing.T, repo string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func prepareScopedRepo(t *testing.T, tomlBody string, files map[string]string) string {
	t.Helper()
	repo := initTestRepo(t)
	for rel, body := range files {
		scopedWrite(t, repo, rel, body)
	}
	scopedWrite(t, repo, ".dfs.toml", tomlBody)
	scopedGit(t, repo, "add", "-A")
	scopedGit(t, repo, "-c", "user.name=Scoped Test", "-c", "user.email=scoped@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", "seed scoped repo")
	return repo
}

func scopedRecordedArgvs(t *testing.T, path string) [][]string {
	t.Helper()
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read argv log: %v", err)
	}
	var recorded [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var argv []string
		if err := json.Unmarshal([]byte(line), &argv); err != nil {
			t.Fatalf("decode argv log line %q: %v", line, err)
		}
		recorded = append(recorded, argv)
	}
	return recorded
}

func scopedReceipt(t *testing.T, repo string) storage.Record {
	t.Helper()
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}
	return storage.Load(filepath.Join(gitDir, storage.StateFileName))
}

func scopedTOML(stub, body string) string {
	return fmt.Sprintf(`
[tests]
command = %s

[tests.scopes]
%s
`, tomlArray(stub, "--full"), body)
}

const scopedRulesBody = `
[[tests.scopes.rules]]
name = "frontend"
paths = ["frontend/**"]
command = %s

[[tests.scopes.rules]]
name = "backend"
paths = ["backend/**"]
command = %s
`

func scopedRulesTOML(stub string) string {
	return scopedTOML(stub, fmt.Sprintf(scopedRulesBody, tomlArray(stub, "--frontend"), tomlArray(stub, "--backend")))
}

func TestScopedRunExecutesOnlyMatchingSuiteAndRecordsHonestReceipt(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
		"frontend/app.ts": "export const a = 1\n",
		"backend/app.go":  "package backend\n",
	})
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.ExitCode != 0 || result.Scope != "scoped:frontend" {
		t.Fatalf("scoped run = %+v, want verified/scoped:frontend", result)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--frontend"}}) {
		t.Fatalf("recorded argv = %v, want only frontend", got)
	}
	state := scopedReceipt(t, repo)
	if state.Target != "scoped:frontend" || state.TreeHash == "" || state.TreeHash != result.TreeHash {
		t.Fatalf("scoped receipt = %+v, result tree=%s", state, result.TreeHash)
	}

	// A clean tree is not scoped confirmation: it falls back to the full suite.
	if err := os.WriteFile(argvLog, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	scopedGit(t, repo, "-c", "user.name=Scoped Test", "-c", "user.email=scoped@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-q", "-am", "commit frontend change")
	clean := Run(Options{ExplicitCwd: repo})
	if clean.Kind != KindVerified || clean.Scope != "all" {
		t.Fatalf("clean tree run = %+v, want verified/all", clean)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
		t.Fatalf("clean tree argv = %v, want full", got)
	}
}

func TestScopedRunMultiScopeUnionInDeclaredOrder(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	tomlBody := scopedTOML(stub, fmt.Sprintf(`
[[tests.scopes.rules]]
name = "frontend"
paths = ["frontend/**"]
command = %s

[[tests.scopes.rules]]
name = "docs"
paths = ["docs/**"]
command = %s
`, tomlArray(stub, "--frontend"), tomlArray(stub, "--docs")))
	repo := prepareScopedRepo(t, tomlBody, map[string]string{
		"frontend/app.ts": "export const a = 1\n",
		"docs/guide.md":   "# Guide\n",
	})
	scopedWrite(t, repo, "docs/guide.md", "# Updated guide\n")
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.Scope != "scoped:frontend,docs" {
		t.Fatalf("multi-scope run = %+v", result)
	}
	want := [][]string{{"--frontend"}, {"--docs"}}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, want) {
		t.Fatalf("recorded argv = %v, want %v", got, want)
	}
	if state := scopedReceipt(t, repo); state.Target != "scoped:frontend,docs" {
		t.Fatalf("receipt = %+v", state)
	}
}

func TestScopedRunOptInDocsOnlyAndUncoveredFallback(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	repo := prepareScopedRepo(t, scopedTOML(stub, fmt.Sprintf(`
allow_no_tests = true
no_test_paths = ["docs/**", "README.md"]

[[tests.scopes.rules]]
name = "backend"
paths = ["backend/**"]
command = %s
`, tomlArray(stub, "--backend"))), map[string]string{
		"README.md":      "# Repo\n",
		"docs/guide.md":  "# Guide\n",
		"backend/app.go": "package backend\n",
	})
	scopedWrite(t, repo, "docs/guide.md", "# Updated guide\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.ExitCode != 0 || result.Scope != "scoped:docs-only" {
		t.Fatalf("docs-only run = %+v", result)
	}
	if got := scopedRecordedArgvs(t, argvLog); len(got) != 0 {
		t.Fatalf("docs-only must not run commands, got %v", got)
	}
	state := scopedReceipt(t, repo)
	if state.Target != "scoped:docs-only" || state.TreeHash == "" || state.TreeHash != result.TreeHash {
		t.Fatalf("docs-only receipt = %+v", state)
	}

	// Adding one uncovered Go file immediately falls back to the full suite.
	scopedWrite(t, repo, "extra.go", "package repo\n")
	scopedWrite(t, repo, "docs/guide.md", "# Further guide edit\n")
	fallback := Run(Options{ExplicitCwd: repo})
	if fallback.Kind != KindVerified || fallback.Scope != "all" {
		t.Fatalf("uncovered fallback = %+v", fallback)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
		t.Fatalf("fallback argv = %v, want full", got)
	}
	if state := scopedReceipt(t, repo); state.Target != "all" {
		t.Fatalf("fallback receipt = %+v", state)
	}
}

func TestScopedRunFailsClosedOnSharedAndConfirmationErrors(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	t.Run("shared-dfs-config-change", func(t *testing.T) {
		argvLog := filepath.Join(t.TempDir(), "argv.log")
		t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
		tomlBody := scopedRulesTOML(stub)
		repo := prepareScopedRepo(t, tomlBody, map[string]string{
			"frontend/app.ts": "export const a = 1\n",
		})
		scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")
		scopedWrite(t, repo, ".dfs.toml", tomlBody+"\n# touched shared config\n")
		result := Run(Options{ExplicitCwd: repo})
		if result.Kind != KindVerified || result.Scope != "all" {
			t.Fatalf("shared config fallback = %+v", result)
		}
		if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
			t.Fatalf("shared config argv = %v", got)
		}
	})

	t.Run("unmatched-untracked-file", func(t *testing.T) {
		argvLog := filepath.Join(t.TempDir(), "argv.log")
		t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
		repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
			"frontend/app.ts": "export const a = 1\n",
		})
		scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")
		scopedWrite(t, repo, "tools/script.sh", "#!/bin/sh\n")
		result := Run(Options{ExplicitCwd: repo})
		if result.Kind != KindVerified || result.Scope != "all" {
			t.Fatalf("unmatched fallback = %+v", result)
		}
	})

	t.Run("missing-head", func(t *testing.T) {
		argvLog := filepath.Join(t.TempDir(), "argv.log")
		t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
		repo := initTestRepo(t)
		scopedWrite(t, repo, ".dfs.toml", scopedRulesTOML(stub))
		scopedWrite(t, repo, "frontend/app.ts", "export const a = 1\n")
		result := Run(Options{ExplicitCwd: repo})
		if result.Kind != KindVerified || result.Scope != "all" {
			t.Fatalf("missing HEAD fallback = %+v", result)
		}
		if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
			t.Fatalf("missing HEAD argv = %v", got)
		}
		if state := scopedReceipt(t, repo); state.Target != "all" {
			t.Fatalf("missing HEAD receipt = %+v", state)
		}
	})
}

func TestScopedRunBypassForFreshAcceptanceTargetAndCI(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	newRepo := func(t *testing.T, argvLog string) string {
		t.Helper()
		t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
		tomlBody := fmt.Sprintf(`
[tests]
command = %s
acceptance_command = %s

[tests.scopes]
%s
`, tomlArray(stub, "--full"), tomlArray(stub, "--acceptance"),
			fmt.Sprintf(scopedRulesBody, tomlArray(stub, "--frontend"), tomlArray(stub, "--backend")))
		repo := prepareScopedRepo(t, tomlBody, map[string]string{
			"frontend/app.ts": "export const a = 1\n",
		})
		scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")
		return repo
	}

	t.Run("fresh", func(t *testing.T) {
		argvLog := filepath.Join(t.TempDir(), "argv.log")
		repo := newRepo(t, argvLog)
		result := Run(Options{ExplicitCwd: repo, Fresh: true})
		if result.Kind != KindVerified || result.Scope != "all" {
			t.Fatalf("fresh run = %+v", result)
		}
		if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
			t.Fatalf("fresh argv = %v", got)
		}
		if state := scopedReceipt(t, repo); state.Target != "all" {
			t.Fatalf("fresh receipt = %+v", state)
		}
	})

	t.Run("acceptance", func(t *testing.T) {
		argvLog := filepath.Join(t.TempDir(), "argv.log")
		repo := newRepo(t, argvLog)
		result := Run(Options{ExplicitCwd: repo, Acceptance: true})
		if result.Kind != KindVerifiedRepository || result.Scope != "acceptance" {
			t.Fatalf("acceptance run = %+v", result)
		}
		if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--acceptance"}}) {
			t.Fatalf("acceptance argv = %v", got)
		}
		if state := scopedReceipt(t, repo); state.Target != "acceptance" {
			t.Fatalf("acceptance receipt = %+v", state)
		}
	})

	t.Run("explicit-target", func(t *testing.T) {
		argvLog := filepath.Join(t.TempDir(), "argv.log")
		repo := newRepo(t, argvLog)
		target := "frontend/app.ts"
		result := Run(Options{ExplicitCwd: repo, Target: &target})
		if result.Kind != KindTargeted || result.Scope != "frontend/app.ts" {
			t.Fatalf("targeted run = %+v", result)
		}
		got := scopedRecordedArgvs(t, argvLog)
		if len(got) != 1 || !reflect.DeepEqual(got[0], []string{"--full", "frontend/app.ts"}) {
			t.Fatalf("targeted argv = %v", got)
		}
	})

	for _, envVar := range []string{"CI", "GITHUB_ACTIONS"} {
		t.Run("ci-env-"+envVar, func(t *testing.T) {
			argvLog := filepath.Join(t.TempDir(), "argv.log")
			repo := newRepo(t, argvLog)
			t.Setenv(envVar, "true")
			result := Run(Options{ExplicitCwd: repo})
			if result.Kind != KindVerified || result.Scope != "all" {
				t.Fatalf("%s run = %+v", envVar, result)
			}
			if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
				t.Fatalf("%s argv = %v", envVar, got)
			}
		})
	}
}

func TestScopedRunZeroTestsBlocksWithoutReceipt(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	body, err := os.ReadFile(stub)
	if err != nil {
		t.Fatal(err)
	}
	name := "pytest"
	if runtime.GOOS == "windows" {
		name = "pytest.exe"
	}
	pytestExe := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(pytestExe, body, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "no tests ran in 0.01s\n")

	tomlBody := scopedTOML(stub, fmt.Sprintf(`
[[tests.scopes.rules]]
name = "frontend"
paths = ["frontend/**"]
command = %s
`, tomlArray(pytestExe, "--frontend")))
	repo := prepareScopedRepo(t, tomlBody, map[string]string{
		"frontend/app.ts": "export const a = 1\n",
	})
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindBlocked || !strings.Contains(result.Reason, "zero test cases executed") {
		t.Fatalf("zero-test scoped run = %+v", result)
	}
	if !strings.Contains(result.Action, "an empty run is not a pass") {
		t.Fatalf("zero-test action = %q", result.Action)
	}
	assertNoReceipt(t, repo)
}

func TestScopedRunMidRunMutationBlocksWithoutReceipt(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "1s")

	repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
		"frontend/app.ts": "export const a = 1\n",
	})
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	done := make(chan Result, 1)
	go func() {
		done <- Run(Options{ExplicitCwd: repo})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if body, err := os.ReadFile(counter); err == nil && strings.TrimSpace(string(body)) != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scoped engine did not start in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
	scopedWrite(t, repo, "frontend/mid-run.ts", "export const b = 3\n")

	select {
	case result := <-done:
		if result.Kind != KindBlocked || !strings.Contains(result.Reason, "worktree changed while tests were running") {
			t.Fatalf("mid-run mutation = %+v", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("scoped run did not return after mid-run mutation")
	}
	assertNoReceipt(t, repo)
}

func TestScopedRunIgnoresExcludedHostTaskArtifacts(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
		"frontend/app.ts": "export const a = 1\n",
	})
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}
	excludeInfo, err := os.OpenFile(filepath.Join(gitDir, "info", "exclude"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := excludeInfo.WriteString("/.pi/tasks/\n"); err != nil {
		excludeInfo.Close()
		t.Fatal(err)
	}
	if err := excludeInfo.Close(); err != nil {
		t.Fatal(err)
	}
	scopedWrite(t, repo, ".pi/tasks/session-1/task.output", "host task log\n")
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.Scope != "scoped:frontend" {
		t.Fatalf("excluded task artifact must not force fallback: %+v", result)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--frontend"}}) {
		t.Fatalf("argv = %v, want frontend only", got)
	}
}

func TestScopedRunCommandFailureBlocksWithoutReceipt(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")
	t.Setenv("DFS_ENGINE_STUB_EXIT", "2")

	repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
		"frontend/app.ts": "export const a = 1\n",
	})
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindBlocked || !strings.Contains(result.Reason, "scoped suite 'frontend' exited 2") {
		t.Fatalf("failing scoped run = %+v", result)
	}
	assertNoReceipt(t, repo)
}
