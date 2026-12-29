package testplan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEvaluateAutoAdmission(t *testing.T) {
	cases := []struct {
		name     string
		input    AdmissionInput
		verdict  AdmissionVerdict
		autoMode bool
		reviewed bool
		contains string
	}{
		{
			name:     "single-go-auto",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 1},
			verdict:  AdmissionAutoImpact,
			autoMode: true,
		},
		{
			name:     "single-python-pytest-auto",
			input:    AdmissionInput{EngineName: "pytest", RootEngines: []string{"Python"}, PythonRunner: "pytest"},
			verdict:  AdmissionAutoImpact,
			autoMode: true,
		},
		{
			name:     "single-node-vitest-auto",
			input:    AdmissionInput{EngineName: "node", RootEngines: []string{"Node"}, NodeRunner: "vitest"},
			verdict:  AdmissionAutoImpact,
			autoMode: true,
		},
		{
			name:     "single-node-jest-auto",
			input:    AdmissionInput{EngineName: "node", RootEngines: []string{"Node"}, NodeRunner: "jest"},
			verdict:  AdmissionAutoImpact,
			autoMode: true,
		},
		{
			name:    "single-node-unknown-full-only",
			input:   AdmissionInput{EngineName: "node", RootEngines: []string{"Node"}, NodeRunner: "node --test"},
			verdict: AdmissionFullOnly,
		},
		{
			name:    "single-node-ambiguous-full-only",
			input:   AdmissionInput{EngineName: "node", RootEngines: []string{"Node"}, NodeRunner: "vitest", NodeAmbiguous: true},
			verdict: AdmissionFullOnly,
		},
		{
			name:     "pure-multi-module-go-auto-impact",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 2, Nested: []DiscoveryCandidate{{Path: "child", Engine: "go"}}},
			verdict:  AdmissionAutoImpact,
			autoMode: true,
		},
		{
			name:     "runtime-only-nested-node-allows-go-auto",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 1, Nested: []DiscoveryCandidate{{Path: "tools/adapters", Engine: "node", RuntimeOnly: true}}},
			verdict:  AdmissionAutoImpact,
			autoMode: true,
		},
		{
			name:     "mixed-root-blocked-without-explicit-cmd",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go", "Node"}},
			verdict:  AdmissionBlockMixedOrNested,
			contains: "go, node",
		},
		{
			name:     "foreign-marker-blocked-without-explicit-cmd",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, ForeignMarkers: []string{"Cargo.toml"}},
			verdict:  AdmissionBlockMixedOrNested,
			contains: "Cargo.toml",
		},
		{
			name:     "nested-non-go-blocked-without-explicit-cmd",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, Nested: []DiscoveryCandidate{{Path: "web", Engine: "node"}}},
			verdict:  AdmissionBlockMixedOrNested,
			contains: "web (node)",
		},
		{
			name:     "nested-go-under-node-blocked",
			input:    AdmissionInput{EngineName: "node", RootEngines: []string{"Node"}, Nested: []DiscoveryCandidate{{Path: "api", Engine: "go"}}},
			verdict:  AdmissionBlockMixedOrNested,
			contains: "api (go)",
		},
		{
			name:    "explicit-command-never-blocked",
			input:   AdmissionInput{TestCommandExplicit: true, EngineName: "node", RootEngines: []string{"Go", "Node"}, ForeignMarkers: []string{"Cargo.toml"}},
			verdict: AdmissionFullOnly,
		},
		{
			name:     "opt-out-enabled-false",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 1, ImpactEnabledSet: true, ImpactEnabled: false},
			verdict:  AdmissionFullOnly,
			autoMode: false,
		},
		{
			name:     "opt-out-mode-off",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 1, ImpactMode: "off"},
			verdict:  AdmissionFullOnly,
			autoMode: false,
		},
		{
			name:     "explicit-reviewed-on",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 1, ImpactMode: "on"},
			verdict:  AdmissionAutoImpact,
			reviewed: true,
		},
		{
			name:    "reuse-full-stays-full-only",
			input:   AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 1, ReuseFull: true},
			verdict: AdmissionFullOnly,
		},
		{
			name:    "resume-stays-full-only",
			input:   AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 1, Resume: true},
			verdict: AdmissionFullOnly,
		},
		{
			name:    "scopes-configured-without-reviewed-impact-stays-full-only",
			input:   AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 1, ScopesEnabled: true},
			verdict: AdmissionFullOnly,
		},
		{
			name:     "scopes-with-reviewed-impact-still-runs-impact",
			input:    AdmissionInput{EngineName: "go", RootEngines: []string{"Go"}, GoModuleCount: 1, ScopesEnabled: true, ImpactMode: "on"},
			verdict:  AdmissionAutoImpact,
			reviewed: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateAutoAdmission(tc.input)
			if got.Verdict != tc.verdict || got.AutoMode != tc.autoMode || got.Reviewed != tc.reviewed {
				t.Fatalf("got %+v, want verdict=%v auto=%v reviewed=%v", got, tc.verdict, tc.autoMode, tc.reviewed)
			}
			if tc.contains != "" && !strings.Contains(got.Reason, tc.contains) {
				t.Fatalf("reason %q missing %q", got.Reason, tc.contains)
			}
			if got.Verdict == AdmissionBlockMixedOrNested && !strings.Contains(got.Action, "inspect --toml") {
				t.Fatalf("block action missing inspect --toml: %q", got.Action)
			}
		})
	}
}

func TestDiscoverForeignEcosystemsDeduplicated(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{
		"rustsvc/Cargo.toml",
		"android/build.gradle",
		"android/settings.gradle.kts",
		"java/pom.xml",
		"dotnet/App.sln",
		"dotnet/Lib.csproj",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cands, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []DiscoveryCandidate{
		{Path: "android", Engine: "gradle"},
		{Path: "dotnet", Engine: "dotnet"},
		{Path: "java", Engine: "maven"},
		{Path: "rustsvc", Engine: "rust"},
	}
	if len(cands) != len(want) {
		t.Fatalf("got %+v, want %+v", cands, want)
	}
	for i := range want {
		if cands[i] != want[i] {
			t.Fatalf("cand[%d] = %+v, want %+v", i, cands[i], want[i])
		}
	}
}

func TestDiscoverRuntimeOnlyNodeSubproject(t *testing.T) {
	write := func(root, rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name        string
		files       map[string]string
		runtimeOnly bool
	}{
		{
			name: "deps-only-runtime-adapter",
			files: map[string]string{
				"package.json": `{"name":"adapter","dependencies":{"lodash":"^4.17.21"},"scripts":{"build":"tsc"}}`,
				"src/index.ts": "export const ok = true;\n",
			},
			runtimeOnly: true,
		},
		{
			name: "has-test-script",
			files: map[string]string{
				"package.json": `{"name":"web","scripts":{"test":"vitest run"}}`,
			},
			runtimeOnly: false,
		},
		{
			name: "has-test-file",
			files: map[string]string{
				"package.json":    `{"name":"web","dependencies":{"zod":"^3.0.0"}}`,
				"src/app.test.ts": "export {};\n",
			},
			runtimeOnly: false,
		},
		{
			name: "has-__tests__-dir",
			files: map[string]string{
				"package.json":     `{"name":"web"}`,
				"__tests__/a.js":   "1;\n",
			},
			runtimeOnly: false,
		},
		{
			name: "has-vitest-devdep",
			files: map[string]string{
				"package.json": `{"name":"web","devDependencies":{"vitest":"^3.0.0"}}`,
			},
			runtimeOnly: false,
		},
		{
			name: "has-workspaces",
			files: map[string]string{
				"package.json": `{"name":"mono","workspaces":["packages/*"]}`,
			},
			runtimeOnly: false,
		},
		{
			name: "malformed-json",
			files: map[string]string{
				"package.json": `{invalid`,
			},
			runtimeOnly: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write(root, "go.mod", "module example.com/root\n")
			for rel, body := range tc.files {
				write(root, "sub/"+rel, body)
			}
			cands, err := Discover(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(cands) != 1 || cands[0].Path != "sub" || cands[0].Engine != "node" || cands[0].RuntimeOnly != tc.runtimeOnly {
				t.Fatalf("got %+v, want RuntimeOnly=%v", cands, tc.runtimeOnly)
			}
		})
	}
}
