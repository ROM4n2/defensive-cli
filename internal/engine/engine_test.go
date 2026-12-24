package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestForEngineLabels(t *testing.T) {
	cases := []struct {
		command []string
		want    string
	}{
		{[]string{"pytest", "-q"}, "pytest"},
		{[]string{"C:/repo/.venv/Scripts/pytest.exe", "-q"}, "pytest"},
		{[]string{"python", "-m", "pytest", "-q"}, "pytest"},
		{[]string{"npm", "test"}, "node"},
		{[]string{"node", "test.js"}, "node"},
		{[]string{"go", "test", "./..."}, "go"},
		{nil, ""},
	}
	for _, item := range cases {
		if got := For(item.command); got != item.want {
			t.Errorf("For(%v) = %q, want %q", item.command, got, item.want)
		}
	}
}

func TestPositiveCountEvidence(t *testing.T) {
	cases := []struct {
		engine string
		output string
		want   int
	}{
		{"pytest", "1 passed in 0.01s", 1},
		{"pytest", "3 passed, 1 skipped in 0.02s", 3},
		{"pytest", "0 passed in 0.01s", 0},
		{"pytest", "2 skipped in 0.01s", 0},
		{"pytest", "no tests ran in 0.01s", 0},
		{"pytest", "", 0},
		{"go", "ok  pkg 0.01s", 0},
		{"go", "ok  pkg 0.01s\n?   pkg2 [no test files]", 0},
		{"go", "ok  pkg 0.01s\nFAIL\tpkg2", 0},
		{"go", "?   pkg [no test files]", 0},
		{"go", "FAIL\tpkg [build failed]", 0},
		{"go", "", 0},
		{"node", "1 passed", 0},
	}
	for _, item := range cases {
		if got := PositiveCount(item.engine, item.output); got != item.want {
			t.Errorf("PositiveCount(%q, %q) = %d, want %d", item.engine, item.output, got, item.want)
		}
	}
}

func TestEmptyRunReasonHeuristics(t *testing.T) {
	cases := []struct {
		engine string
		output string
		want   string
	}{
		{"pytest", "no tests ran in 0.01s", "pytest collected nothing"},
		{"pytest", "3 tests collected in 0.01s", "pytest collected nothing"},
		{"pytest", "1 passed in 0.02s", ""},
		{"pytest", "0 passed in 0.01s", "pytest reported 0 passed"},
		{"pytest", "2 skipped in 0.01s", "every collected test was skipped/deselected"},
		{"pytest", "1 xfailed in 0.01s", "every collected test was skipped/deselected"},
		{"go", "?   pkg [no test files]", "go test found no test files"},
		{"go", "ok  pkg 0.01s", ""},
		{"go", "ok  pkg 0.01s\n?   pkg2 [no test files]", ""},
		{"go", "FAIL\tpkg [build failed]\n?   \tpkg2 [no test files]", ""},
		{"node", "0 passing (2ms)", "node test runner reported 0 passing"},
		{"node", "no test specified", "node test runner reported 0 passing"},
		{"python", "1 passed", ""},
		{"pwsh", "ok  \tpkg\t0.01s\n?   \tpkg2\t[no test files]\n", ""},
		{"pwsh", "?   \tpkg [no test files]", "engine reported '[no test files]'"},
	}
	for _, item := range cases {
		if got := EmptyRunReason(item.engine, item.output); got != item.want {
			t.Errorf("EmptyRunReason(%q, %q) = %q, want %q", item.engine, item.output, got, item.want)
		}
	}
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			return strings.TrimPrefix(item, prefix)
		}
	}
	return ""
}

func TestSpawnEnvPytestSrcLayoutAndDedupe(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	base := []string{"PATH=/usr/bin", "PYTHONDONTWRITEBYTECODE=0", "PYTHONPATH=existing"}
	env := SpawnEnv(root, []string{"pytest", "-q"}, base)
	if got := envValue(env, "PYTHONDONTWRITEBYTECODE"); got != "1" {
		t.Fatalf("PYTHONDONTWRITEBYTECODE = %q", got)
	}
	pythonPath := envValue(env, "PYTHONPATH")
	parts := filepath.SplitList(pythonPath)
	if len(parts) != 2 || parts[0] != "existing" {
		t.Fatalf("PYTHONPATH = %q", pythonPath)
	}
	if resolved, err := filepath.EvalSymlinks(parts[1]); err != nil || filepath.Clean(resolved) != filepath.Clean(resolvePath(src)) {
		t.Fatalf("src entry = %q, want resolved %q (%v)", parts[1], resolvePath(src), err)
	}

	already := append([]string{}, base...)
	already = setEnv(already, "PYTHONPATH", src)
	env = SpawnEnv(root, []string{"pytest", "-q"}, already)
	if got := envValue(env, "PYTHONPATH"); got != src {
		t.Fatalf("existing src entry must prevent duplicates, got %q", got)
	}

	env = SpawnEnv(root, []string{"go", "test", "./..."}, base)
	if got := envValue(env, "PYTHONDONTWRITEBYTECODE"); got != "0" {
		t.Fatalf("non-pytest env must be unchanged, got %q", got)
	}
}

func TestPytestExplicitCollectionOnly(t *testing.T) {
	if !PytestCollectOnly([]string{"python", "-m", "pytest", "-qq", "--collect-only"}) ||
		!PytestCollectOnly([]string{"pytest", "--co"}) ||
		PytestCollectOnly([]string{"pytest", "--", "--co"}) ||
		PytestCollectOnly([]string{"custom", "--collect-only"}) {
		t.Fatal("collection-only classification changed")
	}
}
