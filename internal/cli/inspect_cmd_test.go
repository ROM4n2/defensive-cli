package cli

import (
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
	repo := initCLIRepo(t)
	path := filepath.Join(repo, ".dfs.toml")
	body := []byte("[tests]\ncommand = [\"safe-existing-command\"]\n")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := execCLI("-C", repo, "inspect", "--toml")
	if code != 1 || out != "" || !strings.Contains(errOut, "existing .dfs.toml") {
		t.Fatalf("unexpected verdict: %d %q %q", code, out, errOut)
	}
	if actual, _ := os.ReadFile(path); string(actual) != string(body) {
		t.Fatal("existing config touched")
	}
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
			if code != 1 || out != "" || !strings.HasPrefix(errOut, "[BLOCK]") || strings.Count(strings.TrimSpace(errOut), "\n") != 1 {
				t.Fatalf("unsafe proposal: %d %q %q", code, out, errOut)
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
