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

func scopedCommitPaths(t *testing.T, repo string, paths ...string) {
	t.Helper()
	scopedGit(t, repo, append([]string{"add"}, paths...)...)
	scopedGit(t, repo, "-c", "user.name=Scoped Test", "-c", "user.email=scoped@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", "update scoped paths")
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

func scopedResetLog(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func scopedReceiptPath(t *testing.T, repo string) string {
	t.Helper()
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}
	return filepath.Join(gitDir, storage.StateFileName)
}

func scopedReceipt(t *testing.T, repo string) storage.Record {
	t.Helper()
	return storage.Load(scopedReceiptPath(t, repo))
}

func scopedStateBytes(t *testing.T, repo string) []byte {
	t.Helper()
	body, err := os.ReadFile(scopedReceiptPath(t, repo))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func scopedSaveReceipt(t *testing.T, repo string, record storage.Record) {
	t.Helper()
	if err := storage.Save(scopedReceiptPath(t, repo), record); err != nil {
		t.Fatal(err)
	}
}

func scopedBaselineAll(t *testing.T, repo string) storage.Record {
	t.Helper()
	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.ExitCode != 0 || result.Scope != "all" {
		t.Fatalf("baseline full run = %+v, want verified/all", result)
	}
	record := scopedReceipt(t, repo)
	if record.Target != "all" || record.TreeHash == "" {
		t.Fatalf("baseline receipt = %+v", record)
	}
	return record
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

func TestScopedRunRequiresVerifiedReceiptBaseline(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
		"frontend/app.ts": "export const a = 1\n",
	})
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.Scope != "all" {
		t.Fatalf("no-receipt run = %+v, want verified/all", result)
	}
	if !strings.Contains(result.Notice, "no verified receipt") {
		t.Fatalf("fallback notice = %q", result.Notice)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
		t.Fatalf("argv = %v, want full", got)
	}
	if state := scopedReceipt(t, repo); state.Target != "all" {
		t.Fatalf("receipt = %+v", state)
	}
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
	scopedBaselineAll(t, repo)
	scopedResetLog(t, argvLog)
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.ExitCode != 0 || result.Scope != "scoped:frontend" {
		t.Fatalf("scoped run = %+v, want verified/scoped:frontend", result)
	}
	if result.Notice != "" {
		t.Fatalf("scoped run must not report fallback: %q", result.Notice)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--frontend"}}) {
		t.Fatalf("recorded argv = %v, want only frontend", got)
	}
	state := scopedReceipt(t, repo)
	if state.Target != "scoped:frontend" || state.TreeHash == "" || state.TreeHash != result.TreeHash {
		t.Fatalf("scoped receipt = %+v, result tree=%s", state, result.TreeHash)
	}

	// Committing the same content keeps the tree identical to the receipt: full fallback.
	scopedResetLog(t, argvLog)
	scopedCommitPaths(t, repo, "frontend/app.ts")
	clean := Run(Options{ExplicitCwd: repo})
	if clean.Kind != KindVerified || clean.Scope != "all" {
		t.Fatalf("unchanged tree run = %+v, want verified/all", clean)
	}
	if !strings.Contains(clean.Notice, "no changed paths") {
		t.Fatalf("unchanged fallback notice = %q", clean.Notice)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
		t.Fatalf("unchanged argv = %v, want full", got)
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
	scopedBaselineAll(t, repo)
	scopedResetLog(t, argvLog)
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
	scopedBaselineAll(t, repo)
	scopedResetLog(t, argvLog)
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
	if !strings.Contains(fallback.Notice, "unmatched changed path: extra.go") {
		t.Fatalf("uncovered fallback notice = %q", fallback.Notice)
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
		scopedBaselineAll(t, repo)
		scopedResetLog(t, argvLog)
		scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")
		scopedWrite(t, repo, ".dfs.toml", tomlBody+"\n# touched shared config\n")
		result := Run(Options{ExplicitCwd: repo})
		if result.Kind != KindVerified || result.Scope != "all" {
			t.Fatalf("shared config fallback = %+v", result)
		}
		if !strings.Contains(result.Notice, "shared path changed: .dfs.toml") {
			t.Fatalf("shared config notice = %q", result.Notice)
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
		scopedBaselineAll(t, repo)
		scopedResetLog(t, argvLog)
		scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")
		scopedWrite(t, repo, "tools/script.sh", "#!/bin/sh\n")
		result := Run(Options{ExplicitCwd: repo})
		if result.Kind != KindVerified || result.Scope != "all" {
			t.Fatalf("unmatched fallback = %+v", result)
		}
		if !strings.Contains(result.Notice, "unmatched changed path: tools/script.sh") {
			t.Fatalf("unmatched notice = %q", result.Notice)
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
		if !strings.Contains(result.Notice, "no verified receipt") {
			t.Fatalf("missing HEAD notice = %q", result.Notice)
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
		scopedBaselineAll(t, repo)
		scopedResetLog(t, argvLog)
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
		if !strings.Contains(result.Notice, "fresh") {
			t.Fatalf("fresh notice = %q", result.Notice)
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
		if result.Kind != KindVerifiedRepository || result.Scope != "acceptance" || result.Notice != "" {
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
		if result.Kind != KindTargeted || result.Scope != "frontend/app.ts" || result.Notice != "" {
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
			if !strings.Contains(result.Notice, "CI") {
				t.Fatalf("%s notice = %q", envVar, result.Notice)
			}
			if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
				t.Fatalf("%s argv = %v", envVar, got)
			}
		})
	}
}

func TestScopedRunZeroTestsBlocksAndPreservesBaselineReceipt(t *testing.T) {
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

	tomlBody := scopedTOML(stub, fmt.Sprintf(`
[[tests.scopes.rules]]
name = "frontend"
paths = ["frontend/**"]
command = %s
`, tomlArray(pytestExe, "--frontend")))
	repo := prepareScopedRepo(t, tomlBody, map[string]string{
		"frontend/app.ts": "export const a = 1\n",
	})
	scopedBaselineAll(t, repo)
	before := scopedStateBytes(t, repo)
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "no tests ran in 0.01s\n")
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindBlocked || !strings.Contains(result.Reason, "zero test cases executed") {
		t.Fatalf("zero-test scoped run = %+v", result)
	}
	if !strings.Contains(result.Action, "an empty run is not a pass") {
		t.Fatalf("zero-test action = %q", result.Action)
	}
	if string(scopedStateBytes(t, repo)) != string(before) {
		t.Fatal("failed scoped run must not overwrite the baseline receipt")
	}
}

func TestScopedRunMidRunMutationBlocksAndPreservesBaselineReceipt(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
		"frontend/app.ts": "export const a = 1\n",
	})
	scopedBaselineAll(t, repo)
	before := scopedStateBytes(t, repo)
	counter := filepath.Join(t.TempDir(), "counter.txt")
	t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "1s")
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
	if string(scopedStateBytes(t, repo)) != string(before) {
		t.Fatal("mid-run mutation must not overwrite the baseline receipt")
	}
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
	scopedBaselineAll(t, repo)
	scopedResetLog(t, argvLog)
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

func TestScopedRunCommandFailureBlocksAndPreservesBaselineReceipt(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
		"frontend/app.ts": "export const a = 1\n",
	})
	scopedBaselineAll(t, repo)
	before := scopedStateBytes(t, repo)
	t.Setenv("DFS_ENGINE_STUB_EXIT", "2")
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindBlocked || !strings.Contains(result.Reason, "scoped suite 'frontend' exited 2") {
		t.Fatalf("failing scoped run = %+v", result)
	}
	if string(scopedStateBytes(t, repo)) != string(before) {
		t.Fatal("failed scoped run must not overwrite the baseline receipt")
	}
}

func TestScopedRunRegressionCommittedUntestedCoreThenDocsFallsBack(t *testing.T) {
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
	scopedBaselineAll(t, repo)
	scopedWrite(t, repo, "core/lib.go", "package core\n")
	scopedCommitPaths(t, repo, "core/lib.go")
	scopedWrite(t, repo, "docs/guide.md", "# Updated guide\n")
	scopedResetLog(t, argvLog)

	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.Scope != "all" {
		t.Fatalf("committed untested core must fall back to all: %+v", result)
	}
	if !strings.Contains(result.Notice, "unmatched changed path: core/lib.go") {
		t.Fatalf("fallback notice = %q", result.Notice)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
		t.Fatalf("fallback argv = %v, want full", got)
	}
	if state := scopedReceipt(t, repo); state.Target != "all" {
		t.Fatalf("fallback receipt = %+v", state)
	}
}

func TestScopedRunRegressionInvalidReceiptBaselinesFallBack(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	for _, target := range []string{"frontend/app.ts", "acceptance", "fast", "./..."} {
		t.Run("other-target-"+target, func(t *testing.T) {
			argvLog := filepath.Join(t.TempDir(), "argv.log")
			t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
			repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
				"frontend/app.ts": "export const a = 1\n",
			})
			scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")
			tree, ok := git.WorktreeTreeHash(repo)
			if !ok {
				t.Fatal("cannot compute tree hash")
			}
			scopedSaveReceipt(t, repo, storage.Record{
				TreeHash: tree, Target: target, VerifiedAt: "2026-12-24T00:00:00+00:00",
			})

			result := Run(Options{ExplicitCwd: repo})
			if result.Kind != KindVerified || result.Scope != "all" {
				t.Fatalf("incompatible receipt target must fall back: %+v", result)
			}
			if !strings.Contains(result.Notice, "previous receipt target") {
				t.Fatalf("notice = %q", result.Notice)
			}
			if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
				t.Fatalf("argv = %v, want full", got)
			}
		})
	}

	t.Run("forged-tree", func(t *testing.T) {
		argvLog := filepath.Join(t.TempDir(), "argv.log")
		t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
		repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
			"frontend/app.ts": "export const a = 1\n",
		})
		scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")
		scopedSaveReceipt(t, repo, storage.Record{
			TreeHash: strings.Repeat("a", 40), Target: "all", VerifiedAt: "2026-12-24T00:00:00+00:00",
		})

		result := Run(Options{ExplicitCwd: repo})
		if result.Kind != KindVerified || result.Scope != "all" {
			t.Fatalf("forged tree must fall back: %+v", result)
		}
		if !strings.Contains(result.Notice, "cannot diff the previous receipt tree") {
			t.Fatalf("notice = %q", result.Notice)
		}
		if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--full"}}) {
			t.Fatalf("argv = %v, want full", got)
		}
	})
}

func TestScopedRunScopedToScopedChain(t *testing.T) {
	clearScopedCIEnv(t)
	stub := buildEngineStub(t)
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	t.Setenv("DFS_ENGINE_STUB_ARGV_LOG", argvLog)
	t.Setenv("DFS_ENGINE_STUB_ARGV", "")

	repo := prepareScopedRepo(t, scopedRulesTOML(stub), map[string]string{
		"frontend/app.ts": "export const a = 1\n",
		"backend/app.go":  "package backend\n",
	})
	scopedBaselineAll(t, repo)

	scopedResetLog(t, argvLog)
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 2\n")
	first := Run(Options{ExplicitCwd: repo})
	if first.Kind != KindVerified || first.Scope != "scoped:frontend" {
		t.Fatalf("first scoped run = %+v", first)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--frontend"}}) {
		t.Fatalf("first argv = %v", got)
	}

	scopedResetLog(t, argvLog)
	scopedWrite(t, repo, "backend/app.go", "package backend\n\nfunc Value() int { return 1 }\n")
	second := Run(Options{ExplicitCwd: repo})
	if second.Kind != KindVerified || second.Scope != "scoped:backend" {
		t.Fatalf("second scoped run = %+v", second)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--backend"}}) {
		t.Fatalf("second argv = %v", got)
	}

	scopedResetLog(t, argvLog)
	scopedWrite(t, repo, "frontend/app.ts", "export const a = 3\n")
	third := Run(Options{ExplicitCwd: repo})
	if third.Kind != KindVerified || third.Scope != "scoped:frontend" {
		t.Fatalf("third scoped run = %+v", third)
	}
	if got := scopedRecordedArgvs(t, argvLog); !reflect.DeepEqual(got, [][]string{{"--frontend"}}) {
		t.Fatalf("third argv = %v", got)
	}
	if state := scopedReceipt(t, repo); state.Target != "scoped:frontend" || state.TreeHash != third.TreeHash {
		t.Fatalf("chained receipt = %+v", state)
	}
}
