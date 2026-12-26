package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func inspectFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestInspectRootStaticEntries(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"go", map[string]string{"go.mod": "module example.com/m"}, []string{"go", "test", "./..."}},
		{"pytest ini", map[string]string{"pytest.ini": "[pytest]\n"}, []string{"pytest", "-q"}},
		{"pytest TOML", map[string]string{"pyproject.toml": "[tool.pytest.ini_options]\n"}, []string{"pytest", "-q"}},
		{"pytest declared", map[string]string{"pyproject.toml": "[project.optional-dependencies]\ntest=[\"pytest>=8\"]"}, []string{"pytest", "-q"}},
		{"Jest", map[string]string{"package.json": `{"scripts":{"test":"jest"}}`}, []string{"npm", "test", "--silent"}},
		{"Vitest", map[string]string{"package.json": `{"scripts":{"test":"vitest run"},"packageManager":"pnpm@10.0.0"}`}, []string{"pnpm", "test"}},
		{"Node", map[string]string{"package.json": `{"scripts":{"test":"node --test"}}`, "yarn.lock": ""}, []string{"yarn", "test"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := inspectFixture(t, tc.files)
			facts, err := InspectRoot(root)
			if err != nil || len(facts.Projects) != 1 || !slices.Equal(facts.Projects[0].Command, tc.want) {
				t.Fatalf("facts: %+v, err: %v", facts, err)
			}
			proposal, err := TestCommandTOML(tc.want)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ConfigFileName), []byte(proposal), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(root)
			if err != nil || !slices.Equal(cfg.TestCommand, tc.want) || cfg.Scopes.Configured || cfg.ReuseFull {
				t.Fatalf("proposal changed verification semantics: %+v %v", cfg, err)
			}
		})
	}
}

func TestInspectRootDeclinesUnknownOrMalformed(t *testing.T) {
	for _, files := range []map[string]string{
		{"package.json": "{invalid"},
		{"go.mod": "invalid module text"},
		{"package.json": `{"scripts":{"test":"echo synthetic-placeholder-secret && exit 0"}}`},
		{"package.json": `{"scripts":{"test":"vitest"}}`},
		{"package.json": `{"scripts":{"test":"jest","pretest":"touch sentinel"}}`},
		{"package.json": `{"scripts":{"test":"jest"},"workspaces":["packages/*"]}`},
		{"package.json": `{"scripts":{"test":"vitest run"}}`, "pnpm-workspace.yaml": "packages:\n  - 'packages/*'\n"},
		{"package.json": `{"scripts":{"test":"jest"},"packageManager":"yarn@1"}`, "pnpm-lock.yaml": ""},
		{"pyproject.toml": "[tool"},
		{"pyproject.toml": "[project]\ndependencies=[\"pytest-cov\"]"},
		{"pyproject.toml": strings.Repeat("x", inspectManifestLimit+1)},
		{"setup.py": "raise RuntimeError('never execute')"},
	} {
		facts, err := InspectRoot(inspectFixture(t, files))
		if err != nil || len(facts.Projects) != 1 || len(facts.Projects[0].Command) != 0 ||
			strings.Contains(facts.Projects[0].Note, "synthetic-placeholder-secret") {
			t.Fatalf("unsafe suggestion: %+v %v", facts, err)
		}
	}
}

func TestInspectDoesNotFollowManifestLinkOutsideRoot(t *testing.T) {
	root := t.TempDir()
	external := filepath.Join(t.TempDir(), "package.json")
	if err := os.WriteFile(external, []byte(`{"scripts":{"test":"jest"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(root, "package.json")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	got, err := InspectRoot(root)
	if err != nil || len(got.Projects) != 1 || len(got.Projects[0].Command) != 0 {
		t.Fatalf("followed manifest link: %+v %v", got, err)
	}
}

func TestDetectNodeRunnerParityWithInspect(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		wantRun   string
		wantMatch bool
		wantAmbig bool
		wantCmd   []string
	}{
		{
			name:      "vitest-script",
			files:     map[string]string{"package.json": `{"scripts":{"test":"vitest run"},"devDependencies":{"vitest":"^2.0.0"}}`},
			wantRun:   "vitest",
			wantMatch: true,
			wantCmd:   []string{"npm", "test", "--silent"},
		},
		{
			name:      "jest-script-pnpm",
			files:     map[string]string{"package.json": `{"scripts":{"test":"jest --ci"},"packageManager":"pnpm@10.0.0"}`},
			wantRun:   "jest",
			wantMatch: true,
			wantCmd:   []string{"pnpm", "test"},
		},
		{
			name:      "node-test",
			files:     map[string]string{"package.json": `{"scripts":{"test":"node --test"}}`, "yarn.lock": ""},
			wantRun:   "node --test",
			wantMatch: true,
			wantCmd:   []string{"yarn", "test"},
		},
		{
			name:      "vitest-declared-only",
			files:     map[string]string{"package.json": `{"scripts":{"test":"vitest"},"devDependencies":{"vitest":"^2.0.0"}}`},
			wantRun:   "vitest",
			wantMatch: false,
			wantAmbig: false,
		},
		{
			name:      "dual-declared-ambiguous",
			files:     map[string]string{"package.json": `{"scripts":{"test":"vitest run"},"devDependencies":{"vitest":"^2.0.0","jest":"^29.0.0"}}`},
			wantRun:   "",
			wantAmbig: true,
		},
		{
			name:      "workspaces-ambiguous",
			files:     map[string]string{"package.json": `{"scripts":{"test":"jest"},"workspaces":["packages/*"]}`},
			wantRun:   "",
			wantAmbig: true,
		},
		{
			name:      "pnpm-workspace-ambiguous",
			files:     map[string]string{"package.json": `{"scripts":{"test":"vitest run"}}`, "pnpm-workspace.yaml": "packages:\n  - 'packages/*'\n"},
			wantRun:   "",
			wantAmbig: true,
		},
		{
			name:      "pretest-ambiguous",
			files:     map[string]string{"package.json": `{"scripts":{"test":"jest","pretest":"echo hi"}}`},
			wantRun:   "jest",
			wantMatch: true,
			wantAmbig: true,
		},
		{
			name:      "posttest-ambiguous",
			files:     map[string]string{"package.json": `{"scripts":{"test":"vitest run","posttest":"echo bye"}}`},
			wantRun:   "vitest",
			wantMatch: true,
			wantAmbig: true,
		},
		{
			name:      "missing-package-json",
			files:     map[string]string{"go.mod": "module example.com/x\n"},
			wantRun:   "",
			wantMatch: false,
			wantAmbig: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := inspectFixture(t, tc.files)
			got := DetectNodeRunner(root)
			if got.Runner != tc.wantRun || got.ScriptMatched != tc.wantMatch || got.Ambiguous != tc.wantAmbig || !slices.Equal(got.Command, tc.wantCmd) {
				t.Fatalf("DetectNodeRunner = %+v, want runner=%q match=%v ambig=%v cmd=%v", got, tc.wantRun, tc.wantMatch, tc.wantAmbig, tc.wantCmd)
			}
			if _, ok := tc.files["package.json"]; ok {
				inspected, err := InspectRoot(root)
				if err != nil || len(inspected.Projects) != 1 {
					t.Fatalf("InspectRoot = %+v, err=%v", inspected, err)
				}
				if !slices.Equal(inspected.Projects[0].Command, got.Command) {
					t.Fatalf("command mismatch: inspect=%v detect=%v", inspected.Projects[0].Command, got.Command)
				}
			}
		})
	}

	// jest --runInBand stays ScriptMatched for inspect parity, but must NOT authorize
	// impact/cache execution that omits --runInBand.
	runInBand := DetectNodeRunner(inspectFixture(t, map[string]string{"package.json": `{"scripts":{"test":"jest --runInBand"},"devDependencies":{"jest":"^30.0.0"}}`}))
	if !runInBand.ScriptMatched || runInBand.CanonicalImpactScript {
		t.Fatalf("jest --runInBand = %+v, want ScriptMatched=true CanonicalImpactScript=false", runInBand)
	}
	jestCI := DetectNodeRunner(inspectFixture(t, map[string]string{"package.json": `{"scripts":{"test":"jest --ci"},"devDependencies":{"jest":"^30.0.0"}}`}))
	if !jestCI.ScriptMatched || !jestCI.CanonicalImpactScript {
		t.Fatalf("jest --ci = %+v, want ScriptMatched=true CanonicalImpactScript=true", jestCI)
	}
}
