//go:build pi_e2e

package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	dfsPrefix      = "[DFS-PI] "
	defaultTimeout = 45 * time.Second
	faultTimeout   = 60 * time.Second
)

var (
	piBin, piVersion, candidateBin, shimDir string
	pytestBinDir, pythonExe, gitConfig      string
	repoRoot, moduleRoot                    string
)

func TestMain(m *testing.M) { os.Exit(runMain(m)) }

func runMain(m *testing.M) int {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		fmt.Fprintln(os.Stderr, "cannot locate test source file")
		return 1
	}
	moduleRoot = filepath.Dir(filepath.Dir(filepath.Dir(thisFile)))
	repoRoot = filepath.Dir(moduleRoot)
	tmp, err := os.MkdirTemp("", "dfs-e2-pi-harness-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create harness temp dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	gitConfig = filepath.Join(tmp, "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write gitconfig: %v\n", err)
		return 1
	}

	// Missing Pi or pytest is unverified and must fail hard, never skip.
	foundPi, err := findPi()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Pi required for pi_e2e acceptance: %v\n", err)
		return 1
	}
	piBin = foundPi
	piVersion = strings.TrimSpace(runSimple(tmp, nil, piBin, "--version").stdout)
	if piVersion == "" || !findPytestRuntime() {
		fmt.Fprintln(os.Stderr, "Pi --version or Python pytest runtime check failed")
		return 1
	}

	binName := "dfs-cli"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	candidateDir := filepath.Join(tmp, "candidate")
	candidateBin = filepath.Join(candidateDir, binName)
	shimDir = filepath.Join(tmp, "shim")
	shimSrc := filepath.Join(tmp, "shim.go")
	for _, dir := range []string{candidateDir, shimDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if err := os.WriteFile(shimSrc, []byte(faultShimSource), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write shim source: %v\n", err)
		return 1
	}
	goEnv := mergeEnv(os.Environ(), map[string]string{"CGO_ENABLED": "0"}, "GOFLAGS", "GOWORK", "GOOS", "GOARCH")
	for _, build := range [][]string{
		{"-C", moduleRoot, "build", "-o", candidateBin, "./cmd/dfs-cli"},
		{"build", "-o", filepath.Join(shimDir, binName), shimSrc},
	} {
		cmd := exec.Command("go", build...)
		cmd.Env = goEnv
		if out, buildErr := cmd.CombinedOutput(); buildErr != nil {
			fmt.Fprintf(os.Stderr, "go %v failed: %v\n%s\n", build, buildErr, out)
			return 1
		}
	}
	code := m.Run()
	fmt.Fprintf(os.Stderr, "[E2-Pi] pi_version=%s candidate=%s\n", piVersion, candidateBin)
	return code
}

const faultShimSource = `package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

const tree = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func main() {
	if logPath := os.Getenv("DFS_FAULT_LOG"); logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
			_ = f.Close()
		}
	}
	switch os.Getenv("DFS_FAULT_MODE") {
	case "exit":
		fmt.Fprintln(os.Stderr, "simulated guard crash")
		os.Exit(1)
	case "timeout":
		time.Sleep(30 * time.Second)
	case "empty":
		return
	case "badjson":
		fmt.Print("not json")
	case "whitespace":
		fmt.Print("  \n\t ")
	case "truncated":
		fmt.Print("{\"schema\":\"dfs-stop/1\",\"status\":\"clean\"")
	case "schema2":
		fmt.Print("{\"schema\":\"dfs-stop/2\",\"status\":\"clean\"}")
	case "missing-tree":
		fmt.Print("{\"schema\":\"dfs-stop/1\",\"status\":\"pass\",\"basis\":\"receipt\"}")
	case "conflict-retry":
		fmt.Printf("{\"schema\":\"dfs-stop/1\",\"status\":\"pass\",\"basis\":\"receipt\",\"tree_hash\":\"%s\",\"retry\":true}", tree)
	case "unknown-field":
		fmt.Print("{\"schema\":\"dfs-stop/1\",\"status\":\"clean\",\"extra\":1}")
	case "pass-stderr":
		fmt.Printf("{\"schema\":\"dfs-stop/1\",\"status\":\"pass\",\"basis\":\"receipt\",\"tree_hash\":\"%s\"}\n", tree)
		fmt.Fprintln(os.Stderr, "unexpected stderr")
	case "pass-exit1":
		fmt.Printf("{\"schema\":\"dfs-stop/1\",\"status\":\"pass\",\"basis\":\"receipt\",\"tree_hash\":\"%s\"}\n", tree)
		os.Exit(1)
	case "legacy":
		for _, arg := range os.Args[1:] {
			if arg == "--pi-hook" {
				fmt.Fprint(os.Stderr, "[BLOCK] bad usage: unrecognized arguments: --pi-hook\n[NEXT] run dfs-cli --help.\n")
				os.Exit(1)
			}
		}
		return
	}
}
`

func findPi() (string, error) {
	if found, err := exec.LookPath("pi"); err == nil {
		return found, nil
	}
	candidate := filepath.Join(os.Getenv("APPDATA"), "npm", "pi.cmd")
	if runtime.GOOS == "windows" {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", errors.New("pi executable not found on PATH")
}

func findPytestRuntime() bool {
	pytestBin, err := exec.LookPath("pytest")
	if err != nil {
		rel := filepath.Join(".venv", "bin", "pytest")
		if runtime.GOOS == "windows" {
			rel = filepath.Join(".venv", "Scripts", "pytest.exe")
		}
		pytestBin = filepath.Join(repoRoot, rel)
		if _, statErr := os.Stat(pytestBin); statErr != nil {
			return false
		}
	}
	pytestBinDir = filepath.Dir(pytestBin)
	pythonExe = filepath.Join(pytestBinDir, "python")
	if runtime.GOOS == "windows" {
		pythonExe += ".exe"
	}
	if _, err := os.Stat(pythonExe); err != nil {
		found, lookErr := exec.LookPath("python")
		if lookErr != nil {
			return false
		}
		pythonExe = found
	}
	return runSimple(repoRoot, nil, pythonExe, "-m", "pytest", "--version").code == 0
}

type procResult struct {
	code           int
	stdout, stderr string
}

func runCmd(dir string, env []string, timeout time.Duration, name string, args ...string) (procResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if env == nil {
		env = baseEnv()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return procResult{}, fmt.Errorf("%s %v timed out after %s: %s%s", name, args, timeout, stdout.String(), stderr.String())
	}
	res := procResult{stdout: stdout.String(), stderr: stderr.String()}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return res, err
		}
		res.code = exitErr.ExitCode()
	}
	return res, nil
}

func runSimple(dir string, env []string, name string, args ...string) procResult {
	res, err := runCmd(dir, env, 60*time.Second, name, args...)
	if err != nil {
		return procResult{code: -1, stderr: err.Error()}
	}
	return res
}

func mergeEnv(base []string, overrides map[string]string, unset ...string) []string {
	drop := map[string]bool{}
	for _, key := range unset {
		drop[strings.ToLower(key)] = true
	}
	for key := range overrides {
		drop[strings.ToLower(key)] = true
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, item := range base {
		key := item
		if idx := strings.IndexByte(item, '='); idx >= 0 {
			key = item[:idx]
		}
		if !drop[strings.ToLower(key)] {
			out = append(out, item)
		}
	}
	for key, value := range overrides {
		out = append(out, key+"="+value)
	}
	return out
}

func baseEnv() []string {
	return mergeEnv(os.Environ(), map[string]string{
		"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": gitConfig, "GIT_TERMINAL_PROMPT": "0",
		"PYTHONDONTWRITEBYTECODE": "1",
	}, "PYTHONPATH", "PYTEST_ADDOPTS", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "DFS_FAULT_MODE", "DFS_FAULT_LOG")
}

func piEnv(binDir, fault string) []string {
	path := os.Getenv("PATH")
	if binDir != "" {
		path = binDir + string(os.PathListSeparator) + path
	}
	overrides := map[string]string{"PATH": path}
	if fault != "" {
		overrides["DFS_FAULT_MODE"] = fault
	}
	return mergeEnv(baseEnv(), overrides)
}

func piMissingEnv() []string {
	parts := filepath.SplitList(os.Getenv("PATH"))
	kept := make([]string, 0, len(parts))
	for _, entry := range parts {
		if entry != "" && !dirHasDFSCLI(entry) {
			kept = append(kept, entry)
		}
	}
	return mergeEnv(baseEnv(), map[string]string{"PATH": strings.Join(kept, string(os.PathListSeparator))})
}

func dirHasDFSCLI(dir string) bool {
	for _, name := range []string{"dfs-cli.exe", "dfs-cli.cmd", "dfs-cli.bat", "dfs-cli"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func runCandidateRaw(repo string, args ...string) (procResult, error) {
	return runCmd(repo, mergeEnv(baseEnv(), map[string]string{"PATH": pytestBinDir + string(os.PathListSeparator) + os.Getenv("PATH")}), 90*time.Second, candidateBin, append([]string{"-C", repo}, args...)...)
}

func runCandidate(t *testing.T, repo string, want int, args ...string) procResult {
	t.Helper()
	res, err := runCandidateRaw(repo, args...)
	if err != nil || res.code != want {
		t.Fatalf("candidate %v exited %d (err=%v), want %d\nstdout:\n%s\nstderr:\n%s",
			args, res.code, err, want, res.stdout, res.stderr)
	}
	return res
}

func toString(v any) string {
	s, _ := v.(string)
	return s
}

func requireContains(t *testing.T, haystack, needle, label string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Fatalf("%s: expected to contain %q, got:\n%s", label, needle, haystack)
	}
}

func runGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	res := runSimple(repo, nil, "git", append([]string{"-C", repo}, args...)...)
	if res.code != 0 {
		t.Fatalf("git %v failed (%d): %s%s", args, res.code, res.stdout, res.stderr)
	}
	return strings.TrimSpace(res.stdout)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func initGitRepo(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, path, "init", "-b", "main")
	runGit(t, path, "config", "user.name", "Test User")
	runGit(t, path, "config", "user.email", "test@example.invalid")
	writeFile(t, filepath.Join(path, "README.md"), "# Sample Repo\n")
	runGit(t, path, "add", "README.md")
	runGit(t, path, "commit", "-m", "chore: initial commit")
	return path
}

func stateFile(repo string) string {
	res := runSimple(repo, nil, "git", "-C", repo, "rev-parse", "--absolute-git-dir")
	gitDir := filepath.Join(repo, ".git")
	if res.code == 0 {
		gitDir = strings.TrimSpace(res.stdout)
	}
	return filepath.Join(gitDir, "dfs-state.json")
}

func readState(t *testing.T, repo string) map[string]any {
	t.Helper()
	var state map[string]any
	body, err := os.ReadFile(stateFile(repo))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &state); err != nil {
		t.Fatalf("parse dfs-state.json: %v", err)
	}
	return state
}

func stateFileExists(repo string) bool {
	_, err := os.Stat(stateFile(repo))
	return err == nil
}

func worktreeTreeHash(t *testing.T, repo string) string {
	t.Helper()
	env := mergeEnv(baseEnv(), map[string]string{"GIT_INDEX_FILE": filepath.Join(t.TempDir(), "index")})
	if add := runSimple(repo, env, "git", "-C", repo, "add", "-A"); add.code != 0 {
		t.Fatalf("git add -A failed: %s", add.stderr)
	}
	written := runSimple(repo, env, "git", "-C", repo, "write-tree")
	hash := strings.TrimSpace(written.stdout)
	if written.code != 0 || len(hash) != 40 {
		t.Fatalf("git write-tree = %q (rc=%d, err=%s)", hash, written.code, written.stderr)
	}
	return hash
}

func tomlArray(items []string) string {
	encoded, _ := json.Marshal(items)
	return string(encoded)
}

// seedPytestProject mirrors make_project (pytest.ini + tests/test_sample.py committed).
func seedPytestProject(t *testing.T, path string, extra map[string]string) string {
	t.Helper()
	repo := initGitRepo(t, path)
	writeFile(t, filepath.Join(repo, "pytest.ini"), "[pytest]\n")
	writeFile(t, filepath.Join(repo, "tests", "test_sample.py"), "def test_ok():\n    assert True\n")
	for rel, content := range extra {
		writeFile(t, filepath.Join(repo, filepath.FromSlash(rel)), content)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "chore: seed pytest slice")
	return repo
}

// piRepo mirrors _pi_repo: install --agent pi with the candidate Go binary.
func piRepo(t *testing.T, path, config string) string {
	t.Helper()
	extra := map[string]string(nil)
	if config != "" {
		extra = map[string]string{".dfs.toml": config}
	}
	repo := seedPytestProject(t, path, extra)
	runCandidate(t, repo, 0, "install", "--agent", "pi")
	return repo
}

type piRunResult struct {
	code     int
	stdout   string
	stderr   string
	calls    []string
	events   []map[string]any
	verdicts []map[string]any
}

type piOptions struct {
	timeout   time.Duration
	onRequest func(body string, callNum int) error
}

func chunkBody(delta map[string]any, finish any) string {
	payload := map[string]any{
		"id": "fixture", "object": "chat.completion.chunk", "created": 1, "model": "dfs-fixture",
		"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
	}
	body, _ := json.Marshal(payload)
	return "data: " + string(body) + "\n\n"
}

func runPi(t *testing.T, repo, profile string, env []string, opts piOptions) piRunResult {
	t.Helper()
	if opts.timeout == 0 {
		opts.timeout = defaultTimeout
	}
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	calls := make([]string, 0, 4)
	var cbErr error
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, readErr := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || readErr != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		calls = append(calls, string(raw))
		num := len(calls)
		mu.Unlock()
		if opts.onRequest != nil {
			if localErr := opts.onRequest(string(raw), num); localErr != nil {
				mu.Lock()
				if cbErr == nil {
					cbErr = localErr
				}
				mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, chunkBody(map[string]any{"role": "assistant", "content": "Fixture response."}, nil)+
			chunkBody(map[string]any{}, "stop")+"data: [DONE]\n\n")
	}))
	providerAddr := srv.Listener.Addr().String()
	modelsJSON, _ := json.Marshal(map[string]any{
		"providers": map[string]any{
			"fixture": map[string]any{
				"baseUrl": "http://" + providerAddr + "/v1", "api": "openai-completions",
				"apiKey": "local-fixture", "models": []map[string]any{{"id": "dfs-fixture"}},
			},
		},
	})
	if err := os.WriteFile(filepath.Join(profile, "models.json"), modelsJSON, 0o644); err != nil {
		srv.Close()
		t.Fatal(err)
	}

	res := piRunResult{}
	cmdRes, runErr := runCmd(repo, env, opts.timeout, piBin,
		"--agent-dir", profile, "--approve", "--no-session", "--no-tools",
		"--provider", "fixture", "--model", "dfs-fixture", "--mode", "json", "-p", "Reply briefly.")
	srv.CloseClientConnections()
	srv.Close()
	if conn, dialErr := net.DialTimeout("tcp", providerAddr, time.Second); dialErr == nil {
		_ = conn.Close()
		t.Fatalf("local provider port %s still accepting after shutdown", providerAddr)
	}
	mu.Lock()
	defer mu.Unlock()
	if runErr != nil {
		t.Fatalf("Pi run failed: %v\n%s", runErr, cmdRes.stderr)
	}
	res.code, res.stdout, res.stderr = cmdRes.code, cmdRes.stdout, cmdRes.stderr
	res.calls = append(res.calls, calls...)
	for _, line := range strings.Split(res.stdout, "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "{") {
			var event map[string]any
			if json.Unmarshal([]byte(trimmed), &event) == nil {
				res.events = append(res.events, event)
			}
		}
	}
	for _, line := range strings.Split(res.stderr, "\n") {
		if line = strings.TrimRight(line, "\r"); strings.HasPrefix(line, dfsPrefix) {
			var verdict map[string]any
			if err := json.Unmarshal([]byte(line[len(dfsPrefix):]), &verdict); err != nil {
				t.Fatalf("invalid [DFS-PI] verdict JSON: %v\nline: %s", err, line)
			}
			res.verdicts = append(res.verdicts, verdict)
		}
	}
	return res
}

func dfsStopEntries(events []map[string]any) []map[string]any {
	entries := make([]map[string]any, 0)
	for _, event := range events {
		entry, ok := event["entry"].(map[string]any)
		if event["type"] == "entry_appended" && ok && entry["customType"] == "dfs-stop" {
			entries = append(entries, entry)
		}
	}
	return entries
}

func assertPiSettled(t *testing.T, events []map[string]any) {
	t.Helper()
	settled := make([]map[string]any, 0)
	types := make([]string, 0, len(events))
	for _, event := range events {
		types = append(types, fmt.Sprint(event["type"]))
		if event["type"] == "agent_settled" {
			settled = append(settled, event)
		}
	}
	if want := []map[string]any{{"type": "agent_settled", "aborted": false}}; !reflect.DeepEqual(settled, want) {
		t.Fatalf("agent_settled events = %v, want %v (event types: %s)", settled, want, strings.Join(types, ", "))
	}
}

func requirePiVerdict(t *testing.T, res piRunResult, status string, reasonParts ...string) {
	t.Helper()
	if res.code != 0 {
		t.Fatalf("Pi exited %d, want 0\nstdout://n%s//nstderr://n%s", res.code, res.stdout, res.stderr)
	}
	if len(res.verdicts) != 1 || res.verdicts[0]["status"] != status {
		t.Fatalf("verdicts = %v, want single %s\nstderr: %s", res.verdicts, status, res.stderr)
	}
	verdict := res.verdicts[0]
	if status == "blocked" {
		if len(verdict) != 3 {
			t.Fatalf("blocked verdict must have exactly status/reason/retry: %v", verdict)
		}
		if _, ok := verdict["retry"].(bool); !ok {
			t.Fatalf("blocked verdict retry must be bool: %v", verdict)
		}
	}
	if status == "unavailable" {
		reason, ok := verdict["reason"].(string)
		if len(verdict) != 2 || !ok || strings.TrimSpace(reason) == "" {
			t.Fatalf("unavailable verdict must have only non-empty reason: %v", verdict)
		}
	}
	for _, part := range reasonParts {
		requireContains(t, toString(res.verdicts[0]["reason"]), part, "verdict reason")
	}
}

func assertCleanVerdict(t *testing.T, verdicts []map[string]any) {
	t.Helper()
	if want := []map[string]any{{"status": "clean"}}; !reflect.DeepEqual(verdicts, want) {
		t.Fatalf("verdicts = %v, want %v", verdicts, want)
	}
}

func assertSinglePass(t *testing.T, verdicts []map[string]any, tree string) {
	t.Helper()
	want := []map[string]any{{"status": "pass", "basis": "receipt", "tree_hash": tree}}
	if !reflect.DeepEqual(verdicts, want) {
		t.Fatalf("verdicts = %v, want %v", verdicts, want)
	}
}

func assertPiPass(t *testing.T, repo, profile string, env []string) piRunResult {
	t.Helper()
	res := runPi(t, repo, profile, env, piOptions{})
	if res.code != 0 {
		t.Fatalf("Pi exited %d\nstdout:\n%s\nstderr:\n%s", res.code, res.stdout, res.stderr)
	}
	assertSinglePass(t, res.verdicts, worktreeTreeHash(t, repo))
	if len(res.calls) != 1 {
		t.Fatalf("model call count = %d, want 1", len(res.calls))
	}
	if entries := dfsStopEntries(res.events); len(entries) != 0 {
		t.Fatalf("expected no dfs-stop entries, got %v", entries)
	}
	assertPiSettled(t, res.events)
	return res
}
