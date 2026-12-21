package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadAcceptsSupportedPytestSlices(t *testing.T) {
	markers := []string{"pytest.ini", "pyproject.toml", "setup.py", "setup.cfg", "tox.ini"}
	for _, marker := range markers {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, marker), "")
		cfg, err := Load(root)
		if err != nil {
			t.Fatalf("marker %s rejected: %v", marker, err)
		}
		if len(cfg.TestCommand) != 2 || cfg.TestCommand[0] != "pytest" || cfg.TestCommand[1] != "-q" {
			t.Fatalf("marker %s command = %v", marker, cfg.TestCommand)
		}
		if cfg.MaxFiles != 30 || cfg.MaxChangedLines != 900 || cfg.MaxStopFailures != 3 {
			t.Fatalf("numeric defaults drifted: %+v", cfg)
		}
		if len(cfg.ProtectedPaths) == 0 || len(cfg.SkipMarkers) == 0 {
			t.Fatalf("default rules missing: %+v", cfg)
		}
	}
	for _, dirName := range []string{"tests", "test"} {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, dirName), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(root); err != nil {
			t.Fatalf("root dir marker %s rejected: %v", dirName, err)
		}
	}
}

func TestLoadRejectsUnsupportedInputsWithGaps(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T, root string)
		needle string
	}{
		{"dfs-toml", func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, ".dfs.toml"), "[tests]\n")
		}, ".dfs.toml"},
		{"go-mod", func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, "pytest.ini"), "")
			writeFile(t, filepath.Join(root, "go.mod"), "module example.com/x\n")
		}, "go.mod"},
		{"package-json", func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, "pytest.ini"), "")
			writeFile(t, filepath.Join(root, "package.json"), "{}\n")
		}, "package.json"},
		{"flat", func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, "test_flat.py"), "def test_ok():\n    assert True\n")
		}, "flat pytest"},
		{"nested-pyproject", func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, "pytest.ini"), "")
			writeFile(t, filepath.Join(root, "sub", "pyproject.toml"), "")
		}, "sub/pyproject.toml"},
		{"nested-go", func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, "pytest.ini"), "")
			writeFile(t, filepath.Join(root, "sub", "go.mod"), "module example.com/sub\n")
		}, "sub/go.mod"},
	}
	for _, item := range cases {
		root := t.TempDir()
		item.setup(t, root)
		_, err := Load(root)
		if err == nil {
			t.Errorf("%s: expected unsupported error", item.name)
			continue
		}
		var unsupported *UnsupportedError
		if !errors.As(err, &unsupported) {
			t.Errorf("%s: expected UnsupportedError, got %T", item.name, err)
			continue
		}
		if !strings.Contains(err.Error(), item.needle) || !strings.Contains(err.Error(), "coverage gaps") {
			t.Errorf("%s: error lacks needle/gaps: %v", item.name, err)
		}
	}
}

func TestDetectPytestCommandPrefersProjectVenv(t *testing.T) {
	root := t.TempDir()
	candidate := filepath.Join(root, ".venv", "Scripts", "pytest.exe")
	writeFile(t, candidate, "stub")
	command := DetectPytestCommand(root)
	if len(command) != 2 || command[0] != filepath.ToSlash(candidate) || command[1] != "-q" {
		t.Fatalf("venv pytest command = %v", command)
	}
}
