package architecture

import (
	"slices"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func selfScopeInput(t *testing.T) testplan.ScopeInput {
	t.Helper()
	cfg, err := config.Load(moduleRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Scopes.Configured || !cfg.Scopes.AllowNoTests || len(cfg.FastCommand) != 0 {
		t.Fatal("repository must opt in to scopes without a fast-command override")
	}
	input := testplan.ScopeInput{
		Configured:   cfg.Scopes.Configured,
		AllowNoTests: cfg.Scopes.AllowNoTests,
		NoTestPaths:  cfg.Scopes.NoTestPaths,
		SharedPaths:  cfg.Scopes.SharedPaths,
		ChangeOK:     true,
	}
	for _, rule := range cfg.Scopes.Rules {
		input.Rules = append(input.Rules, testplan.ScopeRule{
			Name: rule.Name, Paths: rule.Paths, Command: rule.Command, AllowNoTests: rule.AllowNoTests,
		})
	}
	return input
}

func selfScopeDecision(input testplan.ScopeInput, paths ...string) testplan.ScopeDecision {
	input.Changes = paths
	return testplan.SelectScopes(input)
}

// Repository-specific rules are intentionally narrower than the public scope
// schema. Widening them to production code needs a reviewed dependency closure.
func TestSelfScopesRunOnlyOwningPackageTests(t *testing.T) {
	input := selfScopeInput(t)
	if len(input.Rules) == 0 {
		t.Fatal("no package rules configured")
	}
	for _, rule := range input.Rules {
		t.Run(rule.Name, func(t *testing.T) {
			if len(rule.Paths) != 1 || rule.AllowNoTests {
				t.Fatalf("expected one test-file glob and a required command: %+v", rule)
			}
			pkg, ok := strings.CutSuffix(rule.Paths[0], "/*_test.go")
			if !ok || strings.ContainsAny(pkg, "*?") {
				t.Fatalf("not a single package's test files: %q", rule.Paths[0])
			}
			want := []string{"go", "test", "-count=1", "./" + pkg}
			if !slices.Equal(rule.Command, want) {
				t.Fatalf("command = %q, want %q", rule.Command, want)
			}

			decision := selfScopeDecision(input, pkg+"/scope_probe_test.go", "README.md")
			if !decision.Active || decision.Fallback || decision.Label != "scoped:"+rule.Name ||
				len(decision.Commands) != 1 || !slices.Equal(decision.Commands[0], want) {
				t.Fatalf("test edit must run only its package: %+v", decision)
			}
			fallback := selfScopeDecision(input, pkg+"/scope_probe_test.go", pkg+"/production.go")
			if !fallback.Fallback {
				t.Fatalf("mixed production and test edits must run full: %+v", fallback)
			}
		})
	}
}

func TestSelfScopesDocsAndFallbackPolicy(t *testing.T) {
	input := selfScopeInput(t)
	if len(input.NoTestPaths) == 0 {
		t.Fatal("empty documentation whitelist")
	}
	for _, name := range input.NoTestPaths {
		if strings.ContainsAny(name, "*?") || !strings.HasSuffix(name, ".md") ||
			(name != "README.md" && name != "README.en.md" && !strings.HasPrefix(name, "docs/")) {
			t.Fatalf("not an explicitly named prose file: %q", name)
		}
		// Test policy, not the prose files themselves: their absence/content
		// must not become an executable test input.
		decision := selfScopeDecision(input, name)
		if !decision.Active || decision.Fallback || decision.Label != "scoped:docs-only" ||
			len(decision.Commands) != 0 {
			t.Fatalf("expected docs-only scope for %q: %+v", name, decision)
		}
	}

	for _, name := range []string{
		".dfs.toml", "go.mod", ".github/workflows/ci.yml", "CHANGELOG.md", "AGENTS.md",
		".gitignore", "internal/install/templates/pi-stop.ts", "tests/enginestub/main.go",
		"internal/run/run.go", "tests/pi/pi_stop_test.go", "docs/new.md", "new.go",
	} {
		decision := selfScopeDecision(input, "README.md", name)
		if !decision.Fallback {
			t.Fatalf("shared, production or unknown path %q must force full: %+v", name, decision)
		}
	}
}
