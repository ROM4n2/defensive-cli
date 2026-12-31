package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestRunLogSpillRulesAndRedaction(t *testing.T) {
	stub := buildEngineStub(t)

	t.Run("passing large output does not spill", func(t *testing.T) {
		repo, _ := preparePytestStubRepo(t, stub, "")
		t.Setenv("DFS_ENGINE_STUB_OUTPUT", strings.Repeat("ok line\n", 55)+"1 passed\n")
		t.Setenv("DFS_ENGINE_STUB_EXIT", "0")
		res := Run(Options{ExplicitCwd: repo})
		if res.Kind != KindVerified || res.LogSpill != nil {
			t.Fatalf("passing run = %+v, want verified with no spill", res)
		}
		if _, err := os.Stat(storage.RunLogPath(filepath.Join(repo, ".git"))); !os.IsNotExist(err) {
			t.Fatalf("unexpected run log on passing run: %v", err)
		}
	})

	t.Run("small failure does not spill", func(t *testing.T) {
		repo, _ := preparePytestStubRepo(t, stub, "")
		t.Setenv("DFS_ENGINE_STUB_OUTPUT", "short failure\n"+"sk-"+strings.Repeat("Z", 28)+"\n")
		t.Setenv("DFS_ENGINE_STUB_EXIT", "1")
		res := Run(Options{ExplicitCwd: repo})
		if res.Kind != KindBlocked || res.LogSpill != nil {
			t.Fatalf("small failure = %+v, want blocked with no spill", res)
		}
		if !strings.Contains(res.Tail, "[REDACTED:") || strings.Contains(res.Tail, strings.Repeat("Z", 28)) {
			t.Fatal("small failure output was not redacted")
		}
	})

	t.Run("large failure spills and redacts secrets", func(t *testing.T) {
		repo, _ := preparePytestStubRepo(t, stub, "")
		secret := "sk-" + strings.Repeat("Z", 28)
		begin := "-----" + "BEGIN RSA PRIVATE KEY-----"
		end := "-----" + "END RSA PRIVATE KEY-----"
		keyBody := "synthetic-private-key-body"
		t.Setenv("DFS_ENGINE_STUB_OUTPUT", "--- FAIL: TestAuth\ntoken="+secret+"\n"+begin+"\n"+keyBody+"\n"+end+"\n"+strings.Repeat("noise line\n", 55)+"FAIL\n")
		t.Setenv("DFS_ENGINE_STUB_EXIT", "1")
		res := Run(Options{ExplicitCwd: repo})
		if res.Kind != KindBlocked || res.ExitCode != 1 || res.LogSpill == nil || res.LogSpill.WriteError != "" {
			t.Fatalf("large failure = %+v, spill=%+v", res, res.LogSpill)
		}
		if res.LogSpill.Redacted < 1 {
			t.Fatalf("expected secret redaction count >= 1, got %+v", res.LogSpill)
		}
		body, err := os.ReadFile(res.LogSpill.Path)
		if err != nil {
			t.Fatalf("read spilled log: %v", err)
		}
		for _, value := range []string{secret, keyBody, begin, end} {
			if strings.Contains(string(body), value) || strings.Contains(res.Tail, value) {
				t.Fatal("secret remained in the inline or persisted failure output")
			}
		}
		if !strings.Contains(string(body), "[REDACTED:") || !strings.Contains(res.Tail, "--- FAIL: TestAuth") {
			t.Fatal("redaction removed useful diagnostics")
		}
		assertNoReceipt(t, repo)
	})

	t.Run("unwritable log path preserves original failure", func(t *testing.T) {
		repo, _ := preparePytestStubRepo(t, stub, "")
		logPath := storage.RunLogPath(filepath.Join(repo, ".git"))
		if err := os.Mkdir(logPath, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(logPath, "keep.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DFS_ENGINE_STUB_OUTPUT", strings.Repeat("noise line\n", 55)+"FAIL\n")
		t.Setenv("DFS_ENGINE_STUB_EXIT", "2")
		res := Run(Options{ExplicitCwd: repo})
		if res.Kind != KindBlocked || res.ExitCode != 1 || !strings.Contains(res.Reason, "exited 2") {
			t.Fatalf("original failure lost: %+v", res)
		}
		if res.LogSpill == nil || res.LogSpill.Path != "" || res.LogSpill.WriteError == "" {
			t.Fatalf("expected WriteError without Path, got %+v", res.LogSpill)
		}
	})
}

func TestFailureOutputInvalidRedactionConfigDoesNotPersist(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "")
	cfg := filepath.Join(repo, ".dfs.toml")
	f, err := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n[leak]\nextra_patterns = [\"CORP-[0-9]+\", \"[\"]\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "CORP-1234\n"+strings.Repeat("noise\n", 55)+"FAIL\n")
	t.Setenv("DFS_ENGINE_STUB_EXIT", "2")
	res := Run(Options{ExplicitCwd: repo})
	if res.Kind != KindBlocked || res.ExitCode != 1 || !strings.Contains(res.Reason, "exited 2") {
		t.Fatalf("failure verdict lost: kind=%v code=%d reason=%s", res.Kind, res.ExitCode, res.Reason)
	}
	if strings.Contains(res.Tail, "CORP-1234") || res.LogSpill == nil || res.LogSpill.Path != "" || res.LogSpill.WriteError == "" {
		t.Fatal("invalid custom regex did not fail closed for failure output")
	}
	if _, err := os.Stat(storage.RunLogPath(filepath.Join(repo, ".git"))); !os.IsNotExist(err) {
		t.Fatal("invalid redaction config persisted a log")
	}
	assertNoReceipt(t, repo)
}
