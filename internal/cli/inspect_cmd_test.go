package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestInspectGoProposalIsReadOnly(t *testing.T) {
	repo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/inspect\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, got, errOut := execCLI("-C", repo, "inspect", "--toml")
	if code != 0 || errOut != "" {
		t.Fatalf("inspect: %d %s %s", code, got, errOut)
	}
	var cfg struct {
		Tests struct{ Command []string }
	}
	if err := toml.Unmarshal([]byte(got), &cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.Tests.Command, " ") != "go test ./..." || strings.Contains(got, "scopes") {
		t.Fatalf("unapproved selection or wrong entry: %s", got)
	}
	for _, file := range []string{".dfs.toml", ".git/dfs-state.json", ".git/dfs-run-progress.json", ".git/dfs-run-last-pass.json"} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(file))); !os.IsNotExist(err) {
			t.Fatalf("inspect wrote %s", file)
		}
	}
}

func TestInspectExistingConfigNotReplaced(t *testing.T) {
	const wantHeader = "# Advisory proposal only: existing .dfs.toml was preserved and not modified."
	t.Run("single_runner_proposal", func(t *testing.T) {
		repo := initCLIRepo(t)
		if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/existing\n"), 0600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(repo, ".dfs.toml")
		body := []byte("[tests]\ncommand = [\"safe-existing-command\"]\n")
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := execCLI("-C", repo, "inspect", "--toml")
		if code != 0 || errOut != "" || !strings.Contains(out, wantHeader) || !strings.Contains(out, "[tests]") {
			t.Fatalf("unexpected verdict: %d %q %q", code, out, errOut)
		}
		if actual, _ := os.ReadFile(path); string(actual) != string(body) {
			t.Fatal("existing config touched")
		}
	})
	t.Run("declined_template", func(t *testing.T) {
		repo := initCLIRepo(t)
		if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/existing\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "package.json"), []byte(`{"scripts":{"test":"jest"}}`), 0600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(repo, ".dfs.toml")
		body := []byte("[tests]\ncommand = [\"safe-existing-command\"]\n")
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := execCLI("-C", repo, "inspect", "--toml")
		if code != 1 || !strings.Contains(out, wantHeader) || !strings.Contains(out, "# [tests]") || !strings.HasPrefix(errOut, "[BLOCK]") {
			t.Fatalf("unexpected verdict: %d %q %q", code, out, errOut)
		}
		var parsed map[string]any
		if err := toml.Unmarshal([]byte(out), &parsed); err != nil || len(parsed) != 0 {
			t.Fatalf("declined template must be valid commented-only TOML: err=%v parsed=%v out=%q", err, parsed, out)
		}
		if actual, _ := os.ReadFile(path); string(actual) != string(body) {
			t.Fatal("existing config touched")
		}
	})
}

func TestInspectDeclinesMixedAndUnknownCommands(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"mixed", map[string]string{"go.mod": "module example.com/m", "package.json": `{"scripts":{"test":"jest"}}`}},
		{"nested", map[string]string{"go.mod": "module example.com/m", "web/package.json": `{"scripts":{"test":"jest"}}`}},
		{"arbitrary", map[string]string{"package.json": `{"scripts":{"test":"touch sentinel && echo synthetic-placeholder-secret"}}`}},
		{"malformed", map[string]string{"package.json": "{invalid"}},
		{"unknown", map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := initCLIRepo(t)
			for name, body := range tc.files {
				p := filepath.Join(repo, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			code, out, errOut := execCLI("-C", repo, "inspect", "--toml")
			if code != 1 || !strings.HasPrefix(errOut, "[BLOCK]") || strings.Count(strings.TrimSpace(errOut), "\n") != 1 {
				t.Fatalf("unsafe proposal: %d %q %q", code, out, errOut)
			}
			var parsed map[string]any
			if err := toml.Unmarshal([]byte(out), &parsed); err != nil || len(parsed) != 0 {
				t.Fatalf("declined template must be valid commented-only TOML: err=%v parsed=%v out=%q", err, parsed, out)
			}
			if !strings.Contains(out, "# [tests]") || strings.Contains(out, "synthetic-placeholder-secret") {
				t.Fatalf("unexpected declined template: %q", out)
			}
			for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
				if line != "" && !strings.HasPrefix(line, "# ") && line != "#" {
					t.Fatalf("declined template has uncommented line %q:\n%s", line, out)
				}
			}
			code, out, errOut = execCLI("-C", repo, "inspect")
			if code != 0 || errOut != "" || !strings.Contains(out, "No proposal:") || strings.Contains(out, "synthetic-placeholder-secret") {
				t.Fatalf("unexpected inspection: %d %q %q", code, out, errOut)
			}
			if _, err := os.Stat(filepath.Join(repo, "sentinel")); !os.IsNotExist(err) {
				t.Fatal("project script executed")
			}
			if tc.name == "nested" {
				code, out, errOut = execCLI("-C", repo, "run", "--discover")
				if code != 0 || !strings.Contains(out, "web (node)") || errOut != "" {
					t.Fatalf("legacy discover changed: %d %q %q", code, out, errOut)
				}
			}
		})
	}
}

func TestInspectEventsFlagsAndBrokenConfig(t *testing.T) {
	code, out, errOut := execCLI("inspect", "--help")
	if code != 0 || !strings.Contains(out, "--events") || errOut != "" {
		t.Fatalf("inspect --help missing --events: %d %q %q", code, out, errOut)
	}
	for _, argv := range [][]string{
		{"inspect", "--events", "--toml"},
		{"inspect", "--toml", "--events"},
		{"inspect", "--events", "--impact"},
		{"inspect", "--impact", "--events"},
		{"inspect", "--events", "--events"},
	} {
		code, _, errOut := execCLI(argv...)
		if code != 1 || !strings.HasPrefix(errOut, "[BLOCK] bad usage") {
			t.Errorf("%v exit=%d, want 1 usage block, stderr=%q", argv, code, errOut)
		}
	}

	repo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests\nbroken"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = execCLI("-C", repo, "inspect", "--events")
	if code != 0 || errOut != "" || !strings.Contains(out, "CLI events") {
		t.Fatalf("inspect --events failed on broken .dfs.toml: %d %q %q", code, out, errOut)
	}
}

func TestInspectStatsFlagsAndBrokenConfig(t *testing.T) {
	code, out, errOut := execCLI("inspect", "--help")
	if code != 0 || !strings.Contains(out, "--stats") || errOut != "" {
		t.Fatalf("inspect --help missing --stats: %d %q %q", code, out, errOut)
	}
	for _, argv := range [][]string{
		{"inspect", "--stats", "--toml"},
		{"inspect", "--toml", "--stats"},
		{"inspect", "--stats", "--impact"},
		{"inspect", "--impact", "--stats"},
		{"inspect", "--stats", "--events"},
		{"inspect", "--events", "--stats"},
		{"inspect", "--stats", "--stats"},
	} {
		code, _, errOut := execCLI(argv...)
		if code != 1 || !strings.HasPrefix(errOut, "[BLOCK] bad usage") {
			t.Errorf("%v exit=%d, want 1 usage block, stderr=%q", argv, code, errOut)
		}
	}

	repo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests\nbroken"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = execCLI("-C", repo, "inspect", "--stats")
	if code != 0 || errOut != "" || !strings.Contains(out, "Run stats") || !strings.Contains(out, "not acceptance evidence") {
		t.Fatalf("inspect --stats failed on broken .dfs.toml: %d %q %q", code, out, errOut)
	}
}

func TestInspectGoWithRuntimeOnlyNestedPackageReturnsProposal(t *testing.T) {
	repo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/root\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "tools", "runtime-adapters")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "package.json"), []byte(`{"name":"adapters","dependencies":{"lodash":"^4.17.21"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, got, errOut := execCLI("-C", repo, "inspect", "--toml")
	if code != 0 || errOut != "" {
		t.Fatalf("expected clean Go proposal with runtime-only node subdir: %d %q %q", code, got, errOut)
	}
	var cfg struct {
		Tests struct{ Command []string }
	}
	if err := toml.Unmarshal([]byte(got), &cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.Tests.Command, " ") != "go test ./..." {
		t.Fatalf("unexpected command: %v", cfg.Tests.Command)
	}
	code, out, errOut := execCLI("-C", repo, "inspect")
	if code != 0 || errOut != "" || !strings.Contains(out, "runtime-only") {
		t.Fatalf("expected runtime-only label in inspect output: %d %q %q", code, out, errOut)
	}
}

func TestInspectMultiModuleGoDeclinedTemplateIncludesScopes(t *testing.T) {
	repo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/root\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	uiDir := filepath.Join(repo, "ui-app")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "go.mod"), []byte("module example.com/ui\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := execCLI("-C", repo, "inspect", "--toml")
	if code != 1 || !strings.HasPrefix(errOut, "[BLOCK]") {
		t.Fatalf("expected declined exit 1: %d %q %q", code, out, errOut)
	}
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(out), &parsed); err != nil || len(parsed) != 0 {
		t.Fatalf("template must parse as empty commented TOML: err=%v parsed=%v out=%q", err, parsed, out)
	}
	if !strings.Contains(out, "# [tests.scopes]") || !strings.Contains(out, `go", "-C", "ui-app", "test", "./..."`) {
		t.Fatalf("expected commented multi-module scope guidance in template:\n%s", out)
	}
}

func TestInspectSchemaWorksAnywhereAndMutuallyExclusive(t *testing.T) {
	// Works outside a Git repository.
	plain := t.TempDir()
	code, out, errOut := execCLI("-C", plain, "inspect", "--schema")
	if code != 0 || errOut != "" {
		t.Fatalf("inspect --schema outside git failed: %d %q %q", code, out, errOut)
	}
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(out), &parsed); err != nil || len(parsed) != 0 {
		t.Fatalf("schema must parse as empty commented TOML: err=%v parsed=%v", err, parsed)
	}
	for _, want := range []string{"[tests]", "[tests.scopes]", "[tests.impact]", "[tests.cache]", "[gate]", "[leak]"} {
		if !strings.Contains(out, want) {
			t.Errorf("inspect --schema missing %q", want)
		}
	}

	// Works even when .dfs.toml already exists or is broken.
	repo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests\nbroken"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out2, errOut := execCLI("-C", repo, "inspect", "--schema")
	if code != 0 || errOut != "" || out2 != out {
		t.Fatalf("inspect --schema failed on broken .dfs.toml: %d %q", code, errOut)
	}

	for _, argv := range [][]string{
		{"inspect", "--schema", "--toml"},
		{"inspect", "--toml", "--schema"},
		{"inspect", "--schema", "--impact"},
		{"inspect", "--schema", "--events"},
		{"inspect", "--schema", "--stats"},
		{"inspect", "--schema", "--schema"},
	} {
		code, _, errOut := execCLI(argv...)
		if code != 1 || !strings.HasPrefix(errOut, "[BLOCK] bad usage") {
			t.Errorf("%v exit=%d, want 1 usage block, stderr=%q", argv, code, errOut)
		}
	}
}

func TestInspectJSONFlagsAndOutputs(t *testing.T) {
	for _, argv := range [][]string{
		{"inspect", "--json"},
		{"inspect", "--toml", "--json"},
		{"inspect", "--json", "--toml"},
		{"inspect", "--schema", "--json"},
		{"inspect", "--impact", "--json", "--json"},
		{"inspect", "--stats", "--json", "--json"},
		{"inspect", "--events", "--json", "--json"},
	} {
		code, out, errOut := execCLI(argv...)
		if code != 1 || out != "" || !strings.HasPrefix(errOut, "[BLOCK] bad usage") {
			t.Errorf("%v exit=%d stdout=%q stderr=%q", argv, code, out, errOut)
		}
	}

	repo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests\nbroken"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{
		{"-C", repo, "inspect", "--stats", "--json"},
		{"-C", repo, "inspect", "--json", "--stats"},
	} {
		rc, out, errOut := execCLI(argv...)
		if rc != 0 || errOut != "" || strings.Contains(out, "[NEXT]") {
			t.Fatalf("%v exit=%d stdout=%q stderr=%q", argv, rc, out, errOut)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(out), &parsed); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", argv, err, out)
		}
		if parsed["schema_version"] != float64(1) || parsed["read_only"] != true || parsed["status"] != "absent" {
			t.Fatalf("%v unexpected JSON: %v", argv, parsed)
		}
	}

	for _, argv := range [][]string{
		{"-C", repo, "inspect", "--events", "--json"},
		{"-C", repo, "inspect", "--json", "--events"},
	} {
		rc, out, errOut := execCLI(argv...)
		if rc != 0 || errOut != "" || strings.Contains(out, "[NEXT]") {
			t.Fatalf("%v exit=%d stdout=%q stderr=%q", argv, rc, out, errOut)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(out), &parsed); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", argv, err, out)
		}
		if parsed["schema_version"] != float64(1) || parsed["read_only"] != true || parsed["count"] != float64(0) {
			t.Fatalf("%v unexpected JSON: %v", argv, parsed)
		}
	}

	impactRepo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(impactRepo, "go.mod"), []byte("module example.com/imp\n\ngo 1.24.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{
		{"-C", impactRepo, "inspect", "--impact", "--json"},
		{"-C", impactRepo, "inspect", "--json", "--impact"},
	} {
		rc, out, errOut := execCLI(argv...)
		if rc != 0 || errOut != "" || strings.Contains(out, "[NEXT]") {
			t.Fatalf("%v exit=%d stdout=%q stderr=%q", argv, rc, out, errOut)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(out), &parsed); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", argv, err, out)
		}
		if parsed["schema_version"] != float64(1) || parsed["read_only"] != true || parsed["advisory"] != true || parsed["decision"] != "fallback" {
			t.Fatalf("%v unexpected JSON: %v", argv, parsed)
		}
		for _, arrKey := range []string{"modules", "matched_triggers", "units"} {
			if _, ok := parsed[arrKey].([]any); !ok {
				t.Fatalf("%v expected non-nil array %q, got %T (%v)", argv, arrKey, parsed[arrKey], parsed[arrKey])
			}
		}
	}
}
