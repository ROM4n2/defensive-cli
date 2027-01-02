package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	candidatePath     string
	sharedGitConfig   string
	harnessTmpDir     string
	e2eModuleRoot     string
	e2eEngineStubOnce sync.Once
	e2eEngineStubPath string
	e2eEngineStubErr  error
	e2eSlots          = make(chan struct{}, e2eParallelLimit())
)

func e2eParallelLimit() int {
	n := runtime.GOMAXPROCS(0)
	if n < 2 {
		return 2
	}
	if n > 6 {
		return 6
	}
	return n
}

func e2eParallel(t *testing.T) {
	t.Helper()
	t.Parallel()
	e2eSlots <- struct{}{}
	t.Cleanup(func() { <-e2eSlots })
}

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	tmp, err := os.MkdirTemp("", "dfs-e2e-harness-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create harness dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	harnessTmpDir = tmp
	sharedGitConfig = filepath.Join(tmp, "gitconfig")
	if err := os.WriteFile(sharedGitConfig, nil, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write isolated gitconfig: %v\n", err)
		return 1
	}
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		fmt.Fprintln(os.Stderr, "cannot locate test source file")
		return 1
	}
	e2eModuleRoot = filepath.Dir(filepath.Dir(filepath.Dir(thisFile)))
	if override := os.Getenv("DFS_E2E_TEST_BINARY"); override != "" {
		candidatePath = override
		return m.Run()
	}
	name := "dfs-cli"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	candidatePath = filepath.Join(tmp, name)
	build := exec.Command("go", "-C", e2eModuleRoot, "build", "-o", candidatePath, "./cmd/dfs-cli")
	build.Env = mergeEnv(os.Environ(), map[string]string{"CGO_ENABLED": "0"})
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "go build candidate failed: %v\n%s\n", err, out)
		return 1
	}
	return m.Run()
}

func buildE2EEngineStub(t *testing.T) string {
	t.Helper()
	e2eEngineStubOnce.Do(func() {
		name := "enginestub"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		exe := filepath.Join(harnessTmpDir, name)
		build := exec.Command("go", "-C", e2eModuleRoot, "build", "-o", exe, "./tests/enginestub")
		build.Env = mergeEnv(os.Environ(), map[string]string{"CGO_ENABLED": "0"})
		if out, err := build.CombinedOutput(); err != nil {
			e2eEngineStubErr = fmt.Errorf("go build enginestub failed: %v\n%s", err, out)
			return
		}
		e2eEngineStubPath = exe
	})
	if e2eEngineStubErr != nil {
		t.Fatal(e2eEngineStubErr)
	}
	return e2eEngineStubPath
}

type procResult struct {
	Code   int
	Stdout string
	Stderr string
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
		if drop[strings.ToLower(key)] {
			continue
		}
		out = append(out, item)
	}
	for key, value := range overrides {
		out = append(out, key+"="+value)
	}
	return out
}

func isolatedGitEnv(overrides map[string]string) []string {
	base := mergeEnv(os.Environ(), map[string]string{
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   sharedGitConfig,
		"GIT_TERMINAL_PROMPT": "0",
	}, "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "PYTHONPATH", "PYTEST_ADDOPTS")
	if overrides != nil {
		return mergeEnv(base, overrides)
	}
	return base
}

func prependPathEnv(dir string) map[string]string {
	return map[string]string{"PATH": dir + string(os.PathListSeparator) + os.Getenv("PATH")}
}

func runProcess(t *testing.T, dir, name string, args []string, env []string, timeout time.Duration) procResult {
	t.Helper()
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("command timed out after %s: %s %v\nstdout:\n%s\nstderr:\n%s",
			timeout, name, args, stdout.String(), stderr.String())
	}
	code := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("failed to start %s %v: %v", name, args, err)
		}
		code = exitErr.ExitCode()
	}
	return procResult{Code: code, Stdout: stdout.String(), Stderr: stderr.String()}
}

type cliOptions struct {
	env     map[string]string
	unset   []string
	timeout time.Duration
}

type cliOption func(*cliOptions)

func withEnv(env map[string]string) cliOption {
	return func(o *cliOptions) { o.env = env }
}

func withUnset(keys ...string) cliOption {
	return func(o *cliOptions) { o.unset = append(o.unset, keys...) }
}

func withTimeout(d time.Duration) cliOption {
	return func(o *cliOptions) { o.timeout = d }
}

func cliEnv(opts cliOptions) []string {
	base := isolatedGitEnv(nil)
	return mergeEnv(base, opts.env, opts.unset...)
}

func runCLI(t *testing.T, repo string, want int, args []string, options ...cliOption) procResult {
	t.Helper()
	if want != 0 && want != 1 {
		t.Fatalf("contract expects binary exit code 0/1, got %d", want)
	}
	var opts cliOptions
	for _, apply := range options {
		apply(&opts)
	}
	res := runProcess(t, repo, candidatePath, args, cliEnv(opts), opts.timeout)
	if res.Code != want {
		t.Fatalf("%s %v exited %d, expected %d\nstdout:\n%s\nstderr:\n%s",
			candidatePath, args, res.Code, want, res.Stdout, res.Stderr)
	}
	return res
}

func runGit(t *testing.T, repo string, args ...string) procResult {
	t.Helper()
	res := runProcess(t, repo, "git", append([]string{"-C", repo}, args...), isolatedGitEnv(nil), 60*time.Second)
	if res.Code != 0 {
		t.Fatalf("git %v failed (%d):\nstdout:\n%s\nstderr:\n%s", args, res.Code, res.Stdout, res.Stderr)
	}
	return res
}

func runGitEnv(t *testing.T, repo string, want int, env map[string]string, args ...string) procResult {
	t.Helper()
	res := runProcess(t, repo, "git", append([]string{"-C", repo}, args...), isolatedGitEnv(env), 60*time.Second)
	if res.Code != want {
		t.Fatalf("git %v exited %d, expected %d\nstdout:\n%s\nstderr:\n%s",
			args, res.Code, want, res.Stdout, res.Stderr)
	}
	return res
}

func initRepo(t *testing.T, path string) string {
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

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeExecFile(t *testing.T, path, content string) {
	t.Helper()
	writeFile(t, path, content)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func gitHead(t *testing.T, repo string) string {
	t.Helper()
	return strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD").Stdout)
}

func requireContains(t *testing.T, haystack, needle, label string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Fatalf("%s: expected to contain %q, got:\n%s", label, needle, haystack)
	}
}

func requireTwoLineBlock(t *testing.T, stderr string) {
	t.Helper()
	lines := strings.Split(strings.TrimRight(stderr, "\r\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "[BLOCK] ") || !strings.HasPrefix(lines[1], "[NEXT] ") {
		t.Fatalf("expected exactly [BLOCK]/[NEXT] on stderr, got %d lines:\n%s", len(lines), stderr)
	}
}

func goHermeticEnv() map[string]string {
	return map[string]string{
		"GOENV":             "off",
		"GOFLAGS":           "",
		"GOPROXY":           "off",
		"GOTOOLCHAIN":       "local",
		"GOWORK":            "off",
		"GIT_CONFIG_GLOBAL": sharedGitConfig,
	}
}
