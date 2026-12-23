package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/storage"
)

func decodePiHookJSON(t *testing.T, raw string) map[string]any {
	t.Helper()
	if !strings.HasSuffix(raw, "\n") || strings.Count(raw, "\n") != 1 {
		t.Fatalf("expected one JSON line, got %q", raw)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	return payload
}

func requireJSONKeys(t *testing.T, payload map[string]any, keys ...string) {
	t.Helper()
	if len(payload) != len(keys) {
		t.Fatalf("payload keys = %v, want %v", payload, keys)
	}
	for _, key := range keys {
		if _, ok := payload[key]; !ok {
			t.Fatalf("missing key %q in %v", key, payload)
		}
	}
}

func callPiHook(repo string, extra ...string) (int, string, string) {
	args := append([]string{"-C", repo, "check", "--mode", "stop", "--pi-hook"}, extra...)
	var stdout, stderr strings.Builder
	code := Main(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestPiHookFourStateJSON(t *testing.T) {
	repo := initCLIRepo(t)
	code, out, errOut := callPiHook(repo)
	if code != 0 || errOut != "" {
		t.Fatalf("clean: code=%d stderr=%q", code, errOut)
	}
	clean := decodePiHookJSON(t, out)
	requireJSONKeys(t, clean, "schema", "status")
	if clean["schema"] != "dfs-stop/1" || clean["status"] != "clean" {
		t.Fatalf("clean payload = %v", clean)
	}

	if err := os.MkdirAll(filepath.Join(repo, ".dfs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".dfs", "note.md"), []byte("n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut = callPiHook(repo); decodePiHookJSON(t, out)["status"] != "clean" || code != 0 || errOut != "" {
		t.Fatalf("private-only: code=%d out=%q stderr=%q", code, out, errOut)
	}

	if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for attempt, wantRetry := range []bool{true, true, false} {
		code, out, errOut = callPiHook(repo)
		if code != 0 || errOut != "" {
			t.Fatalf("blocked attempt %d: code=%d stderr=%q", attempt+1, code, errOut)
		}
		blocked := decodePiHookJSON(t, out)
		requireJSONKeys(t, blocked, "schema", "status", "reason", "retry")
		reason, _ := blocked["reason"].(string)
		if blocked["status"] != "blocked" || blocked["retry"] != wantRetry ||
			!strings.HasPrefix(reason, "[BLOCK] ") || !strings.Contains(reason, "\n[NEXT] ") {
			t.Fatalf("blocked payload = %v", blocked)
		}
	}

	passRepo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(passRepo, "dirty.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree, ok := git.WorktreeTreeHash(passRepo)
	if !ok {
		t.Fatal("worktree tree hash failed")
	}
	if err := storage.Save(filepath.Join(passRepo, ".git", "dfs-state.json"),
		storage.Record{TreeHash: tree, Target: "all"}); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = callPiHook(passRepo)
	if code != 0 || errOut != "" {
		t.Fatalf("pass: code=%d stderr=%q", code, errOut)
	}
	pass := decodePiHookJSON(t, out)
	requireJSONKeys(t, pass, "schema", "status", "basis", "tree_hash")
	if pass["status"] != "pass" || pass["basis"] != "receipt" || pass["tree_hash"] != tree {
		t.Fatalf("pass payload = %v, want tree %s", pass, tree)
	}

	badRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(badRepo, ".dfs.toml"), []byte("[tests\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = callPiHook(badRepo)
	if code != 0 || errOut != "" {
		t.Fatalf("unavailable: code=%d stderr=%q", code, errOut)
	}
	unavailable := decodePiHookJSON(t, out)
	requireJSONKeys(t, unavailable, "schema", "status", "reason")
	reason, _ := unavailable["reason"].(string)
	if unavailable["status"] != "unavailable" || strings.TrimSpace(reason) == "" || strings.Contains(reason, "[BLOCK]") {
		t.Fatalf("unavailable payload = %v", unavailable)
	}
}

func TestPiHookRejectsConflictingAndNonStopFlags(t *testing.T) {
	repo := initCLIRepo(t)
	cases := [][]string{
		{"--pi-hook", "--claude-hook"},
		{"--claude-hook", "--pi-hook"},
		{"--pi-hook", "--mode", "ci"},
		{"--pi-hook", "--mode", "pre-commit"},
		{"--pi-hook", "--only", "hygiene"},
		{"--pi-hook", "--emit-baseline"},
		{"--pi-hook", "--ratchet-guard"},
		{"--pi-hook", "--require-acceptance"},
		{"--pi-hook", "--structure-base", "HEAD"},
	}
	for _, flags := range cases {
		args := append([]string{"-C", repo, "check"}, flags...)
		var stdout, stderr strings.Builder
		if code := Main(args, &stdout, &stderr); code != 1 {
			t.Fatalf("flags %v: code=%d, want 1", flags, code)
		}
		lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
		if stdout.Len() != 0 || len(lines) != 2 ||
			!strings.HasPrefix(lines[0], "[BLOCK] ") || !strings.HasPrefix(lines[1], "[NEXT] ") {
			t.Fatalf("flags %v: stdout=%q stderr=%q", flags, stdout.String(), stderr.String())
		}
	}
}

func TestPiHookWriteFailureReturnsExitOne(t *testing.T) {
	cleanRepo := initCLIRepo(t)
	dirtyRepo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(dirtyRepo, "dirty.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	badRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(badRepo, ".dfs.toml"), []byte("[tests\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{cleanRepo, dirtyRepo, badRepo} {
		var stderr strings.Builder
		code := Main([]string{"-C", repo, "check", "--mode", "stop", "--pi-hook"}, failingWriter{}, &stderr)
		lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
		if code != 1 || len(lines) != 2 ||
			!strings.HasPrefix(lines[0], "[BLOCK] ") || !strings.HasPrefix(lines[1], "[NEXT] ") {
			t.Fatalf("repo %s: code=%d stderr=%q", repo, code, stderr.String())
		}
	}
}
