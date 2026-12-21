package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func moduleRoot(t *testing.T) string {
	t.Helper()
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(workingDir, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("cannot locate go module root from %s: %v", workingDir, err)
	}
	return root
}

func buildEngineStub(t *testing.T) string {
	t.Helper()
	root := moduleRoot(t)
	name := "enginestub"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-o", exe, "./tests/enginestub")
	cmd.Dir = root
	combined, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build enginestub: %v\n%s", err, combined)
	}
	return exe
}

func prepareEngineRepo(t *testing.T, stub string) string {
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
		assertRunsOnce(t, counter)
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
