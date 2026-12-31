package run

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

var (
	engineStubOnce     sync.Once
	engineStubPath     string
	engineStubBuildErr error
	engineStubDir      string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if engineStubDir != "" {
		_ = os.RemoveAll(engineStubDir)
	}
	os.Exit(code)
}

func buildEngineStub(t *testing.T) string {
	t.Helper()
	engineStubOnce.Do(func() {
		workingDir, err := os.Getwd()
		if err != nil {
			engineStubBuildErr = err
			return
		}
		root := filepath.Clean(filepath.Join(workingDir, "..", ".."))
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
			engineStubBuildErr = fmt.Errorf("cannot locate go module root from %s: %w", workingDir, err)
			return
		}
		dir, err := os.MkdirTemp("", "dfs-run-enginestub-")
		if err != nil {
			engineStubBuildErr = err
			return
		}
		engineStubDir = dir
		name := "enginestub"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		exe := filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", exe, "./tests/enginestub")
		cmd.Dir = root
		combined, err := cmd.CombinedOutput()
		if err != nil {
			engineStubBuildErr = fmt.Errorf("build enginestub: %v\n%s", err, combined)
			return
		}
		engineStubPath = exe
	})
	if engineStubBuildErr != nil {
		t.Fatal(engineStubBuildErr)
	}
	return engineStubPath
}

func initTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	initCmd := exec.Command("git", "-C", repo, "init")
	initCmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+gitConfig)
	if combined, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, combined)
	}
	return repo
}

func prepareEngineRepo(t *testing.T, stub string) string {
	t.Helper()
	repo := initTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "pytest.ini"), []byte("[pytest]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(repo, ".venv", "bin", "pytest")
	if runtime.GOOS == "windows" {
		target = filepath.Join(repo, ".venv", "Scripts", "pytest.exe")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(stub)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, body, 0o755); err != nil {
		t.Fatal(err)
	}
	return repo
}

func prepareConfigRepo(t *testing.T, tomlBody string) string {
	t.Helper()
	repo := initTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte(tomlBody), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo
}

func tomlArray(items ...string) string {
	encoded, err := json.Marshal(items)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func readStubArgv(t *testing.T, path string) []string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read stub argv: %v", err)
	}
	var argv []string
	if err := json.Unmarshal(body, &argv); err != nil {
		t.Fatalf("parse stub argv %q: %v", body, err)
	}
	return argv
}

func assertNoReceipt(t *testing.T, repo string) {
	t.Helper()
	state := filepath.Join(repo, ".git", "dfs-state.json")
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("interrupted run must not issue a receipt, stat %s err=%v", state, err)
	}
}

func assertRunsOnce(t *testing.T, counter string) {
	t.Helper()
	body, err := os.ReadFile(counter)
	if err != nil {
		t.Fatalf("read counter: %v", err)
	}
	if lines := strings.Fields(string(body)); len(lines) != 1 || lines[0] != "start" {
		t.Fatalf("engine must run exactly once, counter=%q", string(body))
	}
}

func TestRunTimeoutAndCancelBlockWithoutIssuingReceipt(t *testing.T) {
	stub := buildEngineStub(t)

	t.Run("normal", func(t *testing.T) {
		repo := prepareEngineRepo(t, stub)
		result := Run(Options{ExplicitCwd: repo})
		if result.Kind != KindVerified || result.ExitCode != 0 {
			t.Fatalf("normal run = %+v, want verified/0", result)
		}
		state := filepath.Join(repo, ".git", "dfs-state.json")
		if info, err := os.Stat(state); err != nil || info.Size() == 0 {
			t.Fatalf("normal run must issue a receipt: stat err=%v", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		repo := prepareEngineRepo(t, stub)
		counter := filepath.Join(t.TempDir(), "counter.txt")
		t.Setenv("DFS_ENGINE_STUB_SLEEP", "30s")
		t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
		md := newManualDeadline()
		defer md.Expire()
		fallback := time.AfterFunc(5*time.Second, md.Expire)
		defer fallback.Stop()
		md.expireWhen(4*time.Second, func() bool {
			body, err := os.ReadFile(counter)
			return err == nil && len(strings.Fields(string(body))) >= 1
		})
		started := time.Now()
		result := Run(Options{ExplicitCwd: repo, Context: md, Timeout: time.Minute})
		if result.Kind != KindBlocked || result.ExitCode != 1 {
			t.Fatalf("timeout run = %+v, want blocked/1", result)
		}
		if !strings.Contains(result.Reason, "soft timeout after") {
			t.Fatalf("timeout reason = %q", result.Reason)
		}
		if elapsed := time.Since(started); elapsed > 5*time.Second {
			t.Fatalf("timeout path took %s, want bounded return", elapsed)
		}
		assertNoReceipt(t, repo)
		assertRunsOnce(t, counter)
	})

	t.Run("timeout-wallclock", func(t *testing.T) {
		repo := prepareEngineRepo(t, stub)
		counter := filepath.Join(t.TempDir(), "counter.txt")
		t.Setenv("DFS_ENGINE_STUB_SLEEP", "30s")
		t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
		started := time.Now()
		result := Run(Options{ExplicitCwd: repo, Timeout: 200 * time.Millisecond})
		if result.Kind != KindBlocked || result.ExitCode != 1 {
			t.Fatalf("timeout run = %+v, want blocked/1", result)
		}
		if !strings.Contains(result.Reason, "soft timeout after") {
			t.Fatalf("timeout reason = %q", result.Reason)
		}
		if elapsed := time.Since(started); elapsed > 5*time.Second {
			t.Fatalf("timeout path took %s, want bounded return", elapsed)
		}
		assertNoReceipt(t, repo)
		body, err := os.ReadFile(counter)
		if err != nil && !os.IsNotExist(err) {
			t.Fatalf("read counter: %v", err)
		}
		if lines := strings.Fields(string(body)); len(lines) > 1 || (len(lines) == 1 && lines[0] != "start") {
			t.Fatalf("engine must run at most once on wall-clock timeout, counter=%q", string(body))
		}
	})

	t.Run("cancel", func(t *testing.T) {
		repo := prepareEngineRepo(t, stub)
		counter := filepath.Join(t.TempDir(), "counter.txt")
		t.Setenv("DFS_ENGINE_STUB_SLEEP", "30s")
		t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fallback := time.AfterFunc(5*time.Second, cancel)
		defer fallback.Stop()
		go func() {
			deadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				if body, err := os.ReadFile(counter); err == nil && strings.TrimSpace(string(body)) != "" {
					cancel()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
		started := time.Now()
		result := Run(Options{ExplicitCwd: repo, Context: ctx})
		if result.Kind != KindBlocked || result.ExitCode != 1 {
			t.Fatalf("canceled run = %+v, want blocked/1", result)
		}
		if !strings.Contains(result.Reason, "canceled") {
			t.Fatalf("canceled reason = %q", result.Reason)
		}
		if elapsed := time.Since(started); elapsed > 5*time.Second {
			t.Fatalf("cancel path took %s, want bounded return", elapsed)
		}
		assertNoReceipt(t, repo)
		assertRunsOnce(t, counter)
	})
}

func TestRunFastCommandPreemptsNormalAndRecordsFastReceipt(t *testing.T) {
	stub := buildEngineStub(t)
	argvFile := filepath.Join(t.TempDir(), "argv.json")
	t.Setenv("DFS_ENGINE_STUB_ARGV", argvFile)

	repo := prepareConfigRepo(t, fmt.Sprintf(
		"[tests]\ncommand = %s\nfast_command = %s\n",
		tomlArray(stub, "--normal"), tomlArray(stub, "--fast"),
	))
	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.ExitCode != 0 || result.Scope != "fast" {
		t.Fatalf("fast run = %+v, want verified/fast", result)
	}
	if got := readStubArgv(t, argvFile); !reflect.DeepEqual(got, []string{"--fast"}) {
		t.Fatalf("fast argv = %v", got)
	}
	gitDir, ok := git.Dir(repo)
	if !ok {
		t.Fatal("cannot resolve git dir")
	}
	state := storage.Load(filepath.Join(gitDir, storage.StateFileName))
	if state.Target != "fast" || state.TreeHash == "" {
		t.Fatalf("fast receipt = %+v", state)
	}

	normal := prepareConfigRepo(t, fmt.Sprintf("[tests]\ncommand = %s\n", tomlArray(stub, "--normal")))
	result = Run(Options{ExplicitCwd: normal})
	if result.Kind != KindVerified || result.Scope != "all" {
		t.Fatalf("explicit command run = %+v", result)
	}
	if got := readStubArgv(t, argvFile); !reflect.DeepEqual(got, []string{"--normal"}) {
		t.Fatalf("explicit argv = %v", got)
	}
	gitDir, _ = git.Dir(normal)
	if state := storage.Load(filepath.Join(gitDir, storage.StateFileName)); state.Target != "all" {
		t.Fatalf("explicit receipt = %+v", state)
	}
}

func TestRunAcceptanceBindingAndReceiptCases(t *testing.T) {
	stub := buildEngineStub(t)
	argvFile := filepath.Join(t.TempDir(), "argv.json")
	t.Setenv("DFS_ENGINE_STUB_ARGV", argvFile)
	repo := prepareConfigRepo(t, fmt.Sprintf(
		"[tests]\ncommand = %s\nacceptance_command = %s\n",
		tomlArray(stub, "--quick"), tomlArray(stub, "--acceptance"),
	))
	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.Scope != "all" {
		t.Fatalf("quick run = %+v", result)
	}
	result = Run(Options{ExplicitCwd: repo, Acceptance: true})
	if result.Kind != KindVerifiedRepository || result.ExitCode != 0 || result.Scope != "acceptance" {
		t.Fatalf("acceptance run = %+v", result)
	}
	if got := readStubArgv(t, argvFile); !reflect.DeepEqual(got, []string{"--acceptance"}) {
		t.Fatalf("acceptance argv = %v", got)
	}
	gitDir, _ := git.Dir(repo)
	statePath := filepath.Join(gitDir, storage.StateFileName)
	state := storage.Load(statePath)
	tree, ok := git.WorktreeTreeHash(repo)
	if !ok {
		t.Fatal("cannot compute tree hash")
	}
	expected := receipt.AcceptanceKey(tree, []string{stub, "--acceptance"})
	if state.Target != "acceptance" || state.AcceptanceKey != expected || state.TreeHash != tree {
		t.Fatalf("acceptance receipt = %+v, expected key %s", state, expected)
	}
	result = Run(Options{ExplicitCwd: repo})
	if result.Kind != KindVerified || result.Scope != "all" {
		t.Fatalf("post-acceptance quick run = %+v", result)
	}
	if state = storage.Load(statePath); state.AcceptanceKey != expected || state.Target != "all" {
		t.Fatalf("ordinary run must preserve acceptance key: %+v", state)
	}

	target := "acceptance"
	result = Run(Options{ExplicitCwd: repo, Acceptance: true, Target: &target})
	if result.Kind != KindBlocked || !strings.Contains(result.Reason, "--acceptance cannot be combined with a target") {
		t.Fatalf("acceptance+target = %+v", result)
	}

	noAcceptance := prepareConfigRepo(t, fmt.Sprintf("[tests]\ncommand = %s\n", tomlArray(stub)))
	result = Run(Options{ExplicitCwd: noAcceptance, Acceptance: true})
	if result.Kind != KindBlocked || result.Reason != "run: no repository acceptance command is configured." ||
		!strings.Contains(result.Action, "[tests] acceptance_command") {
		t.Fatalf("missing acceptance command = %+v", result)
	}
}

func TestRunAcceptanceZeroCasesDoesNotIssueReceipt(t *testing.T) {
	stub := buildEngineStub(t)
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "no tests ran in 0.01s\n")
	repo := prepareConfigRepo(t, fmt.Sprintf(
		"[tests]\ncommand = %s\nacceptance_command = %s\n",
		tomlArray(stub, "--quick"), tomlArray(stub, "--acceptance"),
	))
	result := Run(Options{ExplicitCwd: repo, Acceptance: true})
	if result.Kind != KindBlocked || !strings.Contains(result.Reason, "zero test cases executed") {
		t.Fatalf("empty acceptance = %+v", result)
	}
	if !strings.Contains(result.Action, "configure a command that runs real checks") {
		t.Fatalf("empty acceptance action = %q", result.Action)
	}
	assertNoReceipt(t, repo)
}

func TestRunConfigTimeoutWiresSoftTimeout(t *testing.T) {
	stub := buildEngineStub(t)
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "30s")
	repo := prepareConfigRepo(t, fmt.Sprintf(
		"[tests]\ncommand = %s\nrun_timeout_s = 1\n", tomlArray(stub),
	))
	result := Run(Options{ExplicitCwd: repo})
	if result.Kind != KindBlocked || !strings.Contains(result.Reason, "soft timeout after 1s") {
		t.Fatalf("config timeout = %+v", result)
	}
	if !strings.Contains(result.Action, "[tests].run_timeout_s") {
		t.Fatalf("config timeout action = %q", result.Action)
	}
	assertNoReceipt(t, repo)
}

func TestRunConfigErrorsBlockWithoutEngine(t *testing.T) {
	cases := []struct {
		name     string
		tomlBody string
		reason   string
		action   string
	}{
		{
			name: "invalid-toml", tomlBody: "[tests\ncommand = 1\n",
			reason: "not valid TOML", action: "fix .dfs.toml (run `dfs-cli inspect --schema` for valid keys), then re-run `dfs-cli run`.",
		},
		{
			name: "unknown-section", tomlBody: "[run]\ncommand = [\"pytest\"]\n",
			reason: "unknown section [run] in .dfs.toml (did you mean [tests]?)",
			action: "fix .dfs.toml (run `dfs-cli inspect --schema` for valid keys), then re-run `dfs-cli run`.",
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			repo := prepareConfigRepo(t, item.tomlBody)
			counter := filepath.Join(t.TempDir(), "counter.txt")
			t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
			result := Run(Options{ExplicitCwd: repo})
			if result.Kind != KindBlocked || result.ExitCode != 1 {
				t.Fatalf("result = %+v, want blocked", result)
			}
			if !strings.HasPrefix(result.Reason, "run: ") || !strings.Contains(result.Reason, item.reason) {
				t.Fatalf("reason = %q, want %q", result.Reason, item.reason)
			}
			if !strings.Contains(result.Action, item.action) {
				t.Fatalf("action = %q, want %q", result.Action, item.action)
			}
			if _, err := os.Stat(counter); !os.IsNotExist(err) {
				t.Fatalf("engine must not run: stat err=%v", err)
			}
			assertNoReceipt(t, repo)
		})
	}
}
