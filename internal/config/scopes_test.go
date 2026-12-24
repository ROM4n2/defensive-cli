package config

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadDecodesTestScopes(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/x\n")
	writeFile(t, filepath.Join(root, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[tests.scopes]
allow_no_tests = true
no_test_paths = ["docs/**", "README.md"]
shared_paths = ["scripts/**"]

[[tests.scopes.rules]]
name = "frontend"
paths = ["frontend/**", "web/*.ts"]
command = ["npm", "test"]

[[tests.scopes.rules]]
name = "assets"
paths = ["assets/**"]
allow_no_tests = true
`)
	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	scopes := cfg.Scopes
	if !scopes.Configured || !scopes.AllowNoTests {
		t.Fatalf("scopes flags = %+v", scopes)
	}
	if !reflect.DeepEqual(scopes.NoTestPaths, []string{"docs/**", "README.md"}) {
		t.Fatalf("no_test_paths = %v", scopes.NoTestPaths)
	}
	if !reflect.DeepEqual(scopes.SharedPaths, []string{"scripts/**"}) {
		t.Fatalf("shared_paths = %v", scopes.SharedPaths)
	}
	want := []ScopeRule{
		{Name: "frontend", Paths: []string{"frontend/**", "web/*.ts"}, Command: []string{"npm", "test"}},
		{Name: "assets", Paths: []string{"assets/**"}, AllowNoTests: true},
	}
	if !reflect.DeepEqual(scopes.Rules, want) {
		t.Fatalf("rules = %+v, want %+v", scopes.Rules, want)
	}
}

func TestLoadDefaultsScopesInactive(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/x\n")
	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Scopes.Configured || cfg.Scopes.AllowNoTests || len(cfg.Scopes.Rules) != 0 ||
		len(cfg.Scopes.NoTestPaths) != 0 || len(cfg.Scopes.SharedPaths) != 0 {
		t.Fatalf("unconfigured scopes must be zero: %+v", cfg.Scopes)
	}
}

func TestLoadRejectsInvalidTestScopes(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		needle string
	}{
		{
			name:   "non-table-scopes",
			body:   "[tests]\nscopes = \"x\"\n",
			needle: "tests.scopes must be a table",
		},
		{
			name:   "unknown-scope-key",
			body:   "[tests.scopes]\npaths = [\"frontend/**\"]\n",
			needle: "unknown key(s) in [tests.scopes]: paths (allowed: allow_no_tests, no_test_paths, rules, shared_paths)",
		},
		{
			name:   "empty-scopes-section",
			body:   "[tests.scopes]\n",
			needle: "tests.scopes must define at least one rule or no_test_paths",
		},
		{
			name:   "rules-not-array",
			body:   "[tests.scopes]\nrules = \"frontend\"\n",
			needle: "tests.scopes.rules must be an array of tables",
		},
		{
			name:   "rule-not-table",
			body:   "[tests.scopes]\nrules = [\"frontend\"]\n",
			needle: "tests.scopes.rules[0] must be a table",
		},
		{
			name:   "unknown-rule-key",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"frontend/**\"]\ncmd = [\"npm\"]\n",
			needle: "unknown key(s) in tests.scopes.rules[0]: cmd (allowed: allow_no_tests, command, name, paths)",
		},
		{
			name:   "empty-name",
			body:   "[[tests.scopes.rules]]\nname = \" \"\npaths = [\"frontend/**\"]\ncommand = [\"npm\"]\n",
			needle: "tests.scopes.rules[0].name must be a non-empty string",
		},
		{
			name:   "name-type",
			body:   "[[tests.scopes.rules]]\nname = 1\npaths = [\"frontend/**\"]\ncommand = [\"npm\"]\n",
			needle: "tests.scopes.rules[0].name must be a non-empty string",
		},
		{
			name:   "name-chars",
			body:   "[[tests.scopes.rules]]\nname = \"front end\"\npaths = [\"frontend/**\"]\ncommand = [\"npm\"]\n",
			needle: "tests.scopes.rules[0].name must use only letters, digits, '.', '_' or '-'",
		},
		{
			name:   "duplicate-name",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"frontend/**\"]\ncommand = [\"npm\"]\n[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"web/**\"]\ncommand = [\"npm\"]\n",
			needle: "duplicate scope name in tests.scopes.rules: frontend",
		},
		{
			name:   "empty-paths",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = []\ncommand = [\"npm\"]\n",
			needle: "tests.scopes.rules[0].paths must contain at least one pattern",
		},
		{
			name:   "paths-type",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = \"frontend/**\"\ncommand = [\"npm\"]\n",
			needle: "tests.scopes.rules[0].paths must be an array of strings",
		},
		{
			name:   "empty-path-pattern",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"  \"]\ncommand = [\"npm\"]\n",
			needle: "tests.scopes.rules[0].paths[0] must be a non-empty relative glob",
		},
		{
			name:   "absolute-path",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"/frontend/**\"]\ncommand = [\"npm\"]\n",
			needle: "tests.scopes.rules[0].paths[0] must be a relative path glob",
		},
		{
			name:   "backslash-path",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"frontend\\\\**\"]\ncommand = [\"npm\"]\n",
			needle: "tests.scopes.rules[0].paths[0] must use forward slashes",
		},
		{
			name:   "parent-segment",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"../frontend/**\"]\ncommand = [\"npm\"]\n",
			needle: "tests.scopes.rules[0].paths[0] must stay inside the repository root",
		},
		{
			name:   "empty-command-without-opt-in",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"frontend/**\"]\ncommand = []\n",
			needle: "tests.scopes.rules[0].command must contain an executable unless allow_no_tests = true",
		},
		{
			name:   "missing-command-without-opt-in",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"frontend/**\"]\n",
			needle: "tests.scopes.rules[0].command must contain an executable unless allow_no_tests = true",
		},
		{
			name:   "blank-command",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"frontend/**\"]\ncommand = [\"  \", \"test\"]\n",
			needle: "tests.scopes.rules[0].command must contain an executable unless allow_no_tests = true",
		},
		{
			name:   "command-type",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"frontend/**\"]\ncommand = \"npm\"\n",
			needle: "tests.scopes.rules[0].command must be an array of strings",
		},
		{
			name:   "rule-allow-type",
			body:   "[[tests.scopes.rules]]\nname = \"frontend\"\npaths = [\"frontend/**\"]\ncommand = [\"npm\"]\nallow_no_tests = \"yes\"\n",
			needle: "tests.scopes.rules[0].allow_no_tests must be a boolean",
		},
		{
			name:   "allow-no-tests-type",
			body:   "[tests.scopes]\nallow_no_tests = \"yes\"\nno_test_paths = [\"docs/**\"]\n",
			needle: "tests.scopes.allow_no_tests must be a boolean",
		},
		{
			name:   "no-test-paths-type",
			body:   "[tests.scopes]\nno_test_paths = \"docs/**\"\n",
			needle: "tests.scopes.no_test_paths must be an array of strings",
		},
		{
			name:   "shared-paths-type",
			body:   "[tests.scopes]\nshared_paths = [1]\n",
			needle: "tests.scopes.shared_paths must be an array of strings",
		},
		{
			name:   "invalid-shared-glob",
			body:   "[tests.scopes]\nshared_paths = [\"../secret\"]\n",
			needle: "tests.scopes.shared_paths[0] must stay inside the repository root",
		},
		{
			name:   "invalid-no-test-glob",
			body:   "[tests.scopes]\nallow_no_tests = true\nno_test_paths = [\"/abs/**\"]\n",
			needle: "tests.scopes.no_test_paths[0] must be a relative path glob",
		},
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
