package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func makeRerunRepo(t *testing.T) string {
	t.Helper()
	repo := initRepo(t, filepath.Join(t.TempDir(), "rerun repo"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/rerun\ngo 1.22\n")
	writeFile(t, filepath.Join(repo, "rerun_test.go"), `package rerun
import ("testing"; "os"; "time")
func TestRerun(t *testing.T) {
    if ready:=os.Getenv("DFS_RERUN_READY"); ready!="" {
        if err:=os.WriteFile(ready,[]byte("ready"),0600); err!=nil {t.Fatal(err)}
        deadline:=time.Now().Add(30*time.Second)
        for {if _,err:=os.Stat(os.Getenv("DFS_RERUN_RELEASE"));err==nil {break}; if time.Now().After(deadline) {t.Fatal("release timeout")}; time.Sleep(10*time.Millisecond)}
    }
    if os.Getenv("DFS_RERUN_FAIL") == "1" {t.Fatal("rerun sentinel")}
}
`)
	writeFile(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = [\"go\", \"test\", \"-count=1\", \"./...\"]\nacceptance_command = [\"go\", \"test\", \"-count=1\", \"./...\"]\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "test fixture")
	writeFile(t, filepath.Join(repo, "dirty.txt"), "pending changes\n")
	return repo
}

func TestSameTreeFailedRerunRevokesStopReceipt(t *testing.T) {
	e2eParallel(t)
	repo := makeRerunRepo(t)
	pass := goHermeticEnv()
	pass["DFS_RERUN_FAIL"] = "0"
	fail := goHermeticEnv()
	fail["DFS_RERUN_FAIL"] = "1"
	stop := []string{"check", "--mode", "stop"}
	acceptance := []string{"check", "--require-acceptance"}
	statePath := filepath.Join(repo, ".git", "dfs-state.json")
	runCLI(t, repo, 0, []string{"run", "--acceptance"}, withEnv(pass))
	runCLI(t, repo, 0, []string{"run"}, withEnv(pass))
	runCLI(t, repo, 0, stop)
	runCLI(t, repo, 0, acceptance)
	got := runCLI(t, repo, 1, []string{"run"}, withEnv(fail))
	requireContains(t, got.Stdout, "rerun sentinel", "real test failure")
	runCLI(t, repo, 1, stop)
	runCLI(t, repo, 0, acceptance) // ordinary failure must not erase independent proof
	runCLI(t, repo, 0, []string{"run"}, withEnv(pass))
	runCLI(t, repo, 0, stop)

	// A different-tree failure must not overwrite a usable historical baseline.
	previous := string(readFile(t, statePath))
	writeFile(t, filepath.Join(repo, "dirty.txt"), "different tree\n")
	runCLI(t, repo, 1, []string{"run", "--fresh"}, withEnv(fail))
	if got := string(readFile(t, statePath)); got != previous {
		t.Fatalf("different-tree historical receipt changed: %s", got)
	}
	runCLI(t, repo, 1, stop)
	writeFile(t, filepath.Join(repo, "dirty.txt"), "pending changes\n")
	runCLI(t, repo, 0, stop)

	runCLI(t, repo, 0, []string{"run", "rerun_test.go"}, withEnv(pass))
	if got := string(readFile(t, statePath)); got != previous {
		t.Fatalf("successful targeted run changed receipt: %s", got)
	}
	runCLI(t, repo, 1, []string{"run", "rerun_test.go"}, withEnv(fail))
	runCLI(t, repo, 1, stop)
	runCLI(t, repo, 0, acceptance)
	runCLI(t, repo, 0, []string{"run"}, withEnv(pass))

	runCLI(t, repo, 1, []string{"run", "--acceptance"}, withEnv(fail))
	runCLI(t, repo, 0, stop)
	runCLI(t, repo, 1, acceptance)
	runCLI(t, repo, 0, []string{"run", "--acceptance"}, withEnv(pass))
	runCLI(t, repo, 0, stop)
	runCLI(t, repo, 0, acceptance)
	runCLI(t, repo, 1, []string{"run", "--acceptance"}, withEnv(fail))
	runCLI(t, repo, 1, stop)
	runCLI(t, repo, 1, acceptance)
}

func TestConcurrentRerunAndFailedInvalidationStayBlocked(t *testing.T) {
	e2eParallel(t)
	repo := makeRerunRepo(t)
	pass := goHermeticEnv()
	stop := []string{"check", "--mode", "stop"}
	runCLI(t, repo, 0, []string{"run"}, withEnv(pass))
	runCLI(t, repo, 0, stop)
	syncDir := t.TempDir()
	ready, release := filepath.Join(syncDir, "ready"), filepath.Join(syncDir, "release")
	fail := goHermeticEnv()
	fail["DFS_RERUN_FAIL"] = "1"
	fail["DFS_RERUN_READY"] = ready
	fail["DFS_RERUN_RELEASE"] = release
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, candidatePath, "run")
	cmd.Dir = repo
	cmd.Env = cliEnv(cliOptions{env: fail})
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() { _ = os.WriteFile(release, nil, 0600); cancel() }()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rerun never became ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Neither check nor another writer can use the previous receipt while
	// the actual CLI is still executing its failed re-verification.
	runCLI(t, repo, 1, stop, withTimeout(5*time.Second))
	runCLI(t, repo, 1, []string{"run"}, withTimeout(5*time.Second))
	// Force invalidation I/O to fail even as the run's real engine fails.
	// Restore the old readable receipt afterward; the intent must still block.
	statePath := filepath.Join(repo, ".git", "dfs-state.json")
	old := readFile(t, statePath)
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(statePath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		exitErr, ok := err.(*exec.ExitError)
		if !ok || exitErr.ExitCode() != 1 {
			t.Fatalf("rerun exit: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, old, 0600); err != nil {
		t.Fatal(err)
	}
	runCLI(t, repo, 1, stop)
	runCLI(t, repo, 1, []string{"run"}, withEnv(map[string]string{"DFS_RERUN_FAIL": "1"}))
	runCLI(t, repo, 1, stop)
	runCLI(t, repo, 0, []string{"run"}, withEnv(pass))
	runCLI(t, repo, 0, stop)
}

func TestKilledRerunLeavesPendingReceiptUntilRecovery(t *testing.T) {
	e2eParallel(t)
	repo := makeRerunRepo(t)
	pass := goHermeticEnv()
	stop := []string{"check", "--mode", "stop"}
	runCLI(t, repo, 0, []string{"run"}, withEnv(pass))
	syncDir := t.TempDir()
	ready, release := filepath.Join(syncDir, "ready"), filepath.Join(syncDir, "release")
	hold := goHermeticEnv()
	hold["DFS_RERUN_READY"] = ready
	hold["DFS_RERUN_RELEASE"] = release
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, candidatePath, "run")
	cmd.Dir = repo
	cmd.Env = cliEnv(cliOptions{env: hold})
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.WriteFile(release, nil, 0600); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rerun never became ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("unexpected successful killed process")
	}
	// Release a possible Unix orphan test. The killed DFS process can never
	// publish its result. The OS releases its receipt lock automatically.
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	blocked := runCLI(t, repo, 1, stop)
	requireContains(t, blocked.Stderr, "unsettled receipt evidence", "crash marker must survive")
	runCLI(t, repo, 0, []string{"run", "--fresh"}, withEnv(pass))
	runCLI(t, repo, 0, stop)
}
