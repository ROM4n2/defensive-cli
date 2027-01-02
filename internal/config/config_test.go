package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
		if cfg.MapMaxStaleCommits != 20 || cfg.Source != "defaults" || cfg.TestCommandExplicit {
			t.Fatalf("unexpected defaults: %+v", cfg)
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

func TestLoadDetectsEngineFromRootManifests(t *testing.T) {
	cases := []struct {
		name   string
		marker string
		want   []string
	}{
		{"go.mod", "go.mod", []string{"go", "test", "./..."}},
		{"package.json", "package.json", []string{"npm", "test", "--silent"}},
		{"pytest.ini", "pytest.ini", []string{"pytest", "-q"}},
	}
	for _, item := range cases {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, item.marker), "{}\n")
		cfg, err := Load(root)
		if err != nil {
			t.Fatalf("%s: %v", item.name, err)
		}
		if !reflect.DeepEqual(cfg.TestCommand, item.want) {
			t.Fatalf("%s: command = %v, want %v", item.name, cfg.TestCommand, item.want)
		}
		if cfg.TestCommandExplicit {
			t.Fatalf("%s: detected command must not be marked explicit", item.name)
		}
	}
}

func TestLoadDFSConfigParsesSupportedFields(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/x\n")
	writeFile(t, filepath.Join(root, ".dfs.toml"), `
[tests]
command = ["python", "-m", "pytest", "-q"]
fast_command = ["python", "-c", "print('1 passed')"]
acceptance_command = ["python", "-c", "print('acceptance')"]
resume = false
run_timeout_s = 45
reuse_full = false

[gate]
protected_paths = ["secrets/**"]
skip_markers = ["NOQA"]
max_files = 7
max_changed_lines = 70
max_stop_failures = 2
map_max_stale_commits = 0

[leak]
extra_patterns = ["token-[0-9]+"]
`)
	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Source != ".dfs.toml" || !cfg.TestCommandExplicit {
		t.Fatalf("source/explicit flags = %q/%v", cfg.Source, cfg.TestCommandExplicit)
	}
	if !reflect.DeepEqual(cfg.TestCommand, []string{"python", "-m", "pytest", "-q"}) {
		t.Fatalf("command = %v", cfg.TestCommand)
	}
	if !reflect.DeepEqual(cfg.FastCommand, []string{"python", "-c", "print('1 passed')"}) {
		t.Fatalf("fast = %v", cfg.FastCommand)
	}
	if !reflect.DeepEqual(cfg.AcceptanceCommand, []string{"python", "-c", "print('acceptance')"}) {
		t.Fatalf("acceptance = %v", cfg.AcceptanceCommand)
	}
	if cfg.RunTimeoutS != 45 || cfg.Resume || cfg.ReuseFull {
		t.Fatalf("timeout/resume/reuse = %d/%v/%v", cfg.RunTimeoutS, cfg.Resume, cfg.ReuseFull)
	}
	if !reflect.DeepEqual(cfg.ProtectedPaths, []string{"secrets/**"}) {
		t.Fatalf("protected paths = %v", cfg.ProtectedPaths)
	}
	if !reflect.DeepEqual(cfg.SkipMarkers, []string{"NOQA"}) {
		t.Fatalf("skip markers = %v", cfg.SkipMarkers)
	}
	if cfg.MaxFiles != 7 || cfg.MaxChangedLines != 70 || cfg.MaxStopFailures != 2 || cfg.MapMaxStaleCommits != 0 {
		t.Fatalf("gate numbers = %+v", cfg)
	}
	if !reflect.DeepEqual(cfg.LeakExtraPatterns, []string{"token-[0-9]+"}) {
		t.Fatalf("leak patterns = %v", cfg.LeakExtraPatterns)
	}
}

func TestLoadDFSConfigLayeringAndEmptyValues(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/x\n")
	writeFile(t, filepath.Join(root, ".dfs.toml"), `
[tests]
command = []
fast_command = []
[gate]
protected_paths = []
skip_markers = []
`)
	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(cfg.TestCommand, []string{"go", "test", "./..."}) || cfg.TestCommandExplicit {
		t.Fatalf("empty explicit command must fall back to detected: %+v", cfg)
	}
	if cfg.FastCommand != nil {
		t.Fatalf("empty fast_command must be absent, got %v", cfg.FastCommand)
	}
	if len(cfg.ProtectedPaths) != 0 || len(cfg.SkipMarkers) != 0 {
		t.Fatalf("explicit empty gate lists must override defaults: %+v", cfg)
	}
	if cfg.AcceptanceCommand != nil {
		t.Fatalf("missing acceptance_command must be nil, got %v", cfg.AcceptanceCommand)
	}
	// No .dfs.toml defaults to detected command with source defaults.
	plain := t.TempDir()
	writeFile(t, filepath.Join(plain, "package.json"), "{}\n")
	cfg, err = Load(plain)
	if err != nil {
		t.Fatalf("plain load: %v", err)
	}
	if !reflect.DeepEqual(cfg.TestCommand, []string{"npm", "test", "--silent"}) || cfg.Source != "defaults" {
		t.Fatalf("plain config = %+v", cfg)
	}
}

func TestLoadDFSConfigRejectsInvalidAndUnknown(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		needle string
	}{
		{"invalid-toml", "[tests\ncommand = 1\n", "not valid TOML"},
		{"unknown-section-run", "[run]\ncommand = [\"pytest\"]\n", "unknown section [run] in .dfs.toml (did you mean [tests]?)"},
		{"unknown-sections", "[foo]\nx = 1\n[bar]\ny = 2\n", "unknown section(s) in .dfs.toml: bar, foo (allowed: gate, leak, tests)"},
		{"non-table-section", "tests = \"x\"\n", "[tests] must be a table"},
		{"unknown-key-tests", "[tests]\ncmd = [\"pytest\"]\n", "unknown key(s) in [tests]: cmd (allowed: acceptance_command, cache, command, fast_command, go_modules, impact, resume, reuse_full, run_timeout_s, scopes)"},
		{"unknown-key-gate", "[gate]\nmax_file = 5\n", "unknown key(s) in [gate]: max_file (allowed: hygiene, map_max_stale_commits, max_changed_lines, max_files, max_stop_failures, protected_paths, skip_markers)"},
		{"unknown-key-leak", "[leak]\npatterns = [\"foo\"]\n", "unknown key(s) in [leak]: patterns (allowed: extra_patterns)"},
		{"command-type", "[tests]\ncommand = \"pytest\"\n", "tests.command must be an array of strings"},
		{"command-element-type", "[tests]\ncommand = [\"pytest\", 1]\n", "tests.command must be an array of strings"},
		{"fast-type", "[tests]\nfast_command = 1\n", "tests.fast_command must be an array of strings"},
		{"acceptance-empty", "[tests]\nacceptance_command = []\n", "tests.acceptance_command must contain an executable"},
		{"acceptance-blank", "[tests]\nacceptance_command = [\"  \", \"x\"]\n", "tests.acceptance_command must contain an executable"},
		{"resume-type", "[tests]\nresume = \"yes\"\n", "tests.resume must be a boolean"},
		{"reuse-type", "[tests]\nreuse_full = 1\n", "tests.reuse_full must be a boolean"},
		{"timeout-bool", "[tests]\nrun_timeout_s = true\n", "tests.run_timeout_s must be an integer"},
		{"timeout-float", "[tests]\nrun_timeout_s = 1.5\n", "tests.run_timeout_s must be an integer"},
		{"timeout-negative", "[tests]\nrun_timeout_s = -1\n", "tests.run_timeout_s must be >= 0"},
		{"max-files-zero", "[gate]\nmax_files = 0\n", "gate.max_files must be >= 1"},
		{"max-files-type", "[gate]\nmax_files = \"30\"\n", "gate.max_files must be an integer"},
		{"max-lines-zero", "[gate]\nmax_changed_lines = 0\n", "gate.max_changed_lines must be >= 1"},
		{"max-failures-zero", "[gate]\nmax_stop_failures = 0\n", "gate.max_stop_failures must be >= 1"},
		{"stale-negative", "[gate]\nmap_max_stale_commits = -1\n", "gate.map_max_stale_commits must be >= 0"},
		{"protected-type", "[gate]\nprotected_paths = [1]\n", "gate.protected_paths must be an array of strings"},
		{"markers-type", "[gate]\nskip_markers = \"t.Skip(\"\n", "gate.skip_markers must be an array of strings"},
		{"leak-type", "[leak]\nextra_patterns = [1]\n", "leak.extra_patterns must be an array of strings"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, ".dfs.toml"), item.body)
			_, err := Load(root)
			if err == nil {
				t.Fatalf("expected error")
			}
			var cfgErr *ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("expected ConfigError, got %T: %v", err, err)
			}
			if !strings.Contains(err.Error(), item.needle) {
				t.Fatalf("error %q lacks %q", err.Error(), item.needle)
			}
		})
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

func TestConfigErrorUnknownKeyClassification(t *testing.T) {
	unknownCases := []struct {
		name string
		body string
	}{
		{"top-level-section", "[future]\nflag = true\n"},
		{"top-level-run-hint", "[run]\ncommand = [\"go\", \"test\"]\n"},
		{"tests-key", "[tests]\nfuture_opt = true\n"},
		{"impact-key", "[tests.impact]\nfuture_opt = true\n"},
		{"impact-trigger-key", "[[tests.impact.triggers]]\nname = \"a\"\npaths = [\"docs/**\"]\nall = true\nfuture_opt = true\n"},
		{"cache-key", "[tests.cache]\nfuture_opt = true\n"},
		{"scopes-key", "[tests.scopes]\nfuture_opt = true\n"},
		{"scopes-rule-key", "[[tests.scopes.rules]]\nname = \"a\"\npaths = [\"a/**\"]\ncommand = [\"go\", \"test\"]\nfuture_opt = true\n"},
	}
	for _, tc := range unknownCases {
		t.Run("unknown/"+tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, ".dfs.toml"), tc.body)
			_, err := Load(root)
			var cfgErr *ConfigError
			if !errors.As(err, &cfgErr) || !cfgErr.UnknownKey {
				t.Fatalf("expected ConfigError with UnknownKey=true, got %#v (%v)", cfgErr, err)
			}
		})
	}
	syntaxOrTypeCases := []struct {
		name string
		body string
	}{
		{"syntax", "[tests\ncommand = [\"go\"]\n"},
		{"type", "[tests]\nresume = \"yes\"\n"},
		{"value", "[gate]\nmax_files = 0\n"},
		{"impact-ratio", "[tests.impact]\nmax_affected_ratio = 2.0\n"},
		{"cache-range", "[tests.cache]\nmax_full_entries = 99\n"},
	}
	for _, tc := range syntaxOrTypeCases {
		t.Run("non-unknown/"+tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, ".dfs.toml"), tc.body)
			_, err := Load(root)
			var cfgErr *ConfigError
			if !errors.As(err, &cfgErr) || cfgErr.UnknownKey {
				t.Fatalf("expected ConfigError with UnknownKey=false, got %#v (%v)", cfgErr, err)
			}
		})
	}
}
