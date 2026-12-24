package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/internal/storage"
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
		t.Setenv("DFS_ENGINE_STUB_OUTPUT", "short failure\n")
		t.Setenv("DFS_ENGINE_STUB_EXIT", "1")
		res := Run(Options{ExplicitCwd: repo})
		if res.Kind != KindBlocked || res.LogSpill != nil {
			t.Fatalf("small failure = %+v, want blocked with no spill", res)
		}
	})

	t.Run("large failure spills and redacts secrets", func(t *testing.T) {
		repo, _ := preparePytestStubRepo(t, stub, "")
		secret := "sk-" + strings.Repeat("Z", 28)
		t.Setenv("DFS_ENGINE_STUB_OUTPUT", "token="+secret+"\n"+strings.Repeat("noise line\n", 55)+"FAIL\n")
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
		if strings.Contains(string(body), secret) || !strings.Contains(string(body), "[REDACTED:") {
			t.Fatalf("secret not redacted in spilled log: %s", body)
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
