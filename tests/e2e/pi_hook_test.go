package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func piHookArgs(extra ...string) []string {
	return append([]string{"check", "--mode", "stop", "--pi-hook"}, extra...)
}

func decodePiHookLine(t *testing.T, raw string) map[string]any {
	t.Helper()
	if !strings.HasSuffix(raw, "\n") || strings.Count(raw, "\n") != 1 {
		t.Fatalf("expected one JSON line, got %q", raw)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("parse pi-hook JSON %q: %v", raw, err)
	}
	return payload
}

func piHookKeys(t *testing.T, payload map[string]any, keys ...string) {
	t.Helper()
	if len(payload) != len(keys) {
		t.Fatalf("keys mismatch: got %v, want %v", payload, keys)
	}
	for _, key := range keys {
		if _, ok := payload[key]; !ok {
			t.Fatalf("missing %q in %v", key, payload)
		}
	}
}

func TestPiHookBinaryPassCleanAndBlockedStates(t *testing.T) {
	e2eParallel(t)
	passRepo := initRepo(t, filepath.Join(t.TempDir(), "pass repo"))
	writeFile(t, filepath.Join(passRepo, "go.mod"), "module example.com/pihook\n\ngo 1.22\n")
	writeFile(t, filepath.Join(passRepo, "ok_test.go"), "package pihook\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")
	runGit(t, passRepo, "add", "go.mod", "ok_test.go")
	runGit(t, passRepo, "commit", "-m", "seed Go test fixture")
	writeFile(t, filepath.Join(passRepo, "README.md"), "# Dirty but verified\n")

	env := goHermeticEnv()
	runCLI(t, passRepo, 0, []string{"run"}, withEnv(env))
	statePath := filepath.Join(passRepo, ".git", "dfs-state.json")
	beforeState := readFile(t, statePath)
	passRes := runCLI(t, passRepo, 0, piHookArgs(), withEnv(env))
	if passRes.Stderr != "" {
		t.Fatalf("pass stderr = %q", passRes.Stderr)
	}
	pass := decodePiHookLine(t, passRes.Stdout)
	piHookKeys(t, pass, "schema", "status", "basis", "tree_hash")
	stateTree, _ := receiptState(t, passRepo)["tree_hash"].(string)
	if pass["schema"] != "dfs-stop/1" || pass["status"] != "pass" || pass["basis"] != "receipt" ||
		pass["tree_hash"] != stateTree || stateTree == "" {
		t.Fatalf("pass payload = %v, state tree = %q", pass, stateTree)
	}
	if !bytes.Equal(beforeState, readFile(t, statePath)) {
		t.Fatal("pi-hook pass modified receipt state")
	}

	cleanRepo := initRepo(t, filepath.Join(t.TempDir(), "clean repo"))
	cleanRes := runCLI(t, cleanRepo, 0, piHookArgs(), withEnv(env))
	clean := decodePiHookLine(t, cleanRes.Stdout)
	piHookKeys(t, clean, "schema", "status")
	if cleanRes.Stderr != "" || clean["status"] != "clean" {
		t.Fatalf("clean = %v, stderr %q", clean, cleanRes.Stderr)
	}
	writeFile(t, filepath.Join(cleanRepo, ".dfs", "notes.md"), "private\n")
	privateRes := runCLI(t, cleanRepo, 0, piHookArgs(), withEnv(env))
	if private := decodePiHookLine(t, privateRes.Stdout); private["status"] != "clean" {
		t.Fatalf("private-only = %v", private)
	}

	dirtyRepo := initRepo(t, filepath.Join(t.TempDir(), "dirty repo"))
	writeFile(t, filepath.Join(dirtyRepo, "dirty.txt"), "x\n")
	for attempt, wantRetry := range []bool{true, true, false} {
		res := runCLI(t, dirtyRepo, 0, piHookArgs(), withEnv(env))
		blocked := decodePiHookLine(t, res.Stdout)
		piHookKeys(t, blocked, "schema", "status", "reason", "retry")
		reason, _ := blocked["reason"].(string)
		if res.Stderr != "" || blocked["status"] != "blocked" || blocked["retry"] != wantRetry ||
			!strings.HasPrefix(reason, "[BLOCK] ") || !strings.Contains(reason, "\n[NEXT] ") {
			t.Fatalf("blocked attempt %d = %v stderr=%q", attempt+1, blocked, res.Stderr)
		}
	}
	if fc, _ := receiptState(t, dirtyRepo)["fail_count"].(float64); fc != 3 {
		t.Fatalf("fail_count = %v, want 3", fc)
	}
}

func TestPiHookBinaryUnavailableWriteFailureAndUsage(t *testing.T) {
	e2eParallel(t)
	badConfigRepo := initRepo(t, filepath.Join(t.TempDir(), "bad config"))
	writeFile(t, filepath.Join(badConfigRepo, ".dfs.toml"), "[tests\n")
	res := runCLI(t, badConfigRepo, 0, piHookArgs())
	unavailable := decodePiHookLine(t, res.Stdout)
	piHookKeys(t, unavailable, "schema", "status", "reason")
	reason, _ := unavailable["reason"].(string)
	if res.Stderr != "" || unavailable["status"] != "unavailable" ||
		strings.TrimSpace(reason) == "" || strings.Contains(reason, "[BLOCK]") {
		t.Fatalf("invalid config payload = %v, stderr %q", unavailable, res.Stderr)
	}

	saveFailRepo := initRepo(t, filepath.Join(t.TempDir(), "save failure"))
	writeFile(t, filepath.Join(saveFailRepo, "dirty.txt"), "x\n")
	statePath := filepath.Join(saveFailRepo, ".git", "dfs-state.json")
	if err := os.Mkdir(statePath, 0o755); err != nil {
		t.Fatal(err)
	}
	saveRes := runCLI(t, saveFailRepo, 0, piHookArgs())
	savePayload := decodePiHookLine(t, saveRes.Stdout)
	piHookKeys(t, savePayload, "schema", "status", "reason")
	if saveRes.Stderr != "" || savePayload["status"] != "unavailable" {
		t.Fatalf("state save failure payload = %v, stderr %q", savePayload, saveRes.Stderr)
	}

	writeBlockedRepo := initRepo(t, filepath.Join(t.TempDir(), "write failure"))
	writeFile(t, filepath.Join(writeBlockedRepo, "dirty.txt"), "x\n")
	sink := filepath.Join(t.TempDir(), "readonly-stdout.txt")
	if err := os.WriteFile(sink, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	readonly, err := os.Open(sink)
	if err != nil {
		t.Fatal(err)
	}
	defer readonly.Close()
	cmd := exec.Command(candidatePath, append([]string{"-C", writeBlockedRepo}, piHookArgs()...)...)
	cmd.Dir = writeBlockedRepo
	cmd.Env = isolatedGitEnv(nil)
	cmd.Stdout = readonly
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("stdout write failure err = %v, want exit 1", runErr)
	}
	requireTwoLineBlock(t, stderr.String())
	info, statErr := os.Stat(sink)
	if statErr != nil || info.Size() != 0 {
		t.Fatalf("readonly sink should stay empty: info=%v err=%v", info, statErr)
	}

	usageRepo := initRepo(t, filepath.Join(t.TempDir(), "usage repo"))
	for _, args := range [][]string{
		piHookArgs("--claude-hook"),
		{"check", "--pi-hook", "--mode", "ci"},
		{"check", "--pi-hook", "--only", "leak"},
	} {
		u := runCLI(t, usageRepo, 1, args)
		if u.Stdout != "" {
			t.Fatalf("usage error wrote stdout %q for %v", u.Stdout, args)
		}
		requireTwoLineBlock(t, u.Stderr)
	}
}
