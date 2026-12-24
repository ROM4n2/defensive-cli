package testplan

import (
	"reflect"
	"strings"
	"testing"
)

func scopeRules() []ScopeRule {
	return []ScopeRule{
		{Name: "frontend", Paths: []string{"frontend/**", "web/*.ts"}, Command: []string{"npm", "test", "--silent"}},
		{Name: "backend", Paths: []string{"backend/**", "*.go"}, Command: []string{"go", "test", "./backend/..."}},
		{Name: "docs", Paths: []string{"docs/**"}, Command: []string{"markdownlint", "docs"}},
	}
}

func scopedInput(changes ...string) ScopeInput {
	return ScopeInput{
		Configured: true,
		Rules:      scopeRules(),
		Changes:    changes,
		ChangeOK:   true,
	}
}

func TestSelectScopesInactiveWhenUnconfigured(t *testing.T) {
	decision := SelectScopes(ScopeInput{Changes: []string{"frontend/app.tsx"}, ChangeOK: true})
	if decision.Active || decision.Fallback || decision.Label != "" || len(decision.Commands) != 0 {
		t.Fatalf("unconfigured decision = %+v", decision)
	}
}

func TestSelectScopesSingleScope(t *testing.T) {
	decision := SelectScopes(scopedInput("frontend/app.tsx"))
	if !decision.Active || decision.Fallback {
		t.Fatalf("decision = %+v", decision)
	}
	if decision.Label != "scoped:frontend" || decision.NoTestsAllowed {
		t.Fatalf("label/opt-in = %q/%v", decision.Label, decision.NoTestsAllowed)
	}
	wantRequired := []SelectedScope{
		{Name: "frontend", Command: []string{"npm", "test", "--silent"}},
	}
	if !reflect.DeepEqual(decision.Required, wantRequired) {
		t.Fatalf("required = %+v", decision.Required)
	}
	if !reflect.DeepEqual(decision.Commands, [][]string{{"npm", "test", "--silent"}}) {
		t.Fatalf("commands = %+v", decision.Commands)
	}
	if len(decision.Skipped) != 2 {
		t.Fatalf("skipped = %+v", decision.Skipped)
	}
	for _, skipped := range decision.Skipped {
		if skipped.Reason == "" {
			t.Fatalf("skipped scope %q has no reason", skipped.Name)
		}
	}
	if decision.Skipped[0].Name != "backend" || decision.Skipped[1].Name != "docs" {
		t.Fatalf("skipped order = %+v", decision.Skipped)
	}
}

func TestSelectScopesUnionKeepsDeclaredOrder(t *testing.T) {
	decision := SelectScopes(scopedInput("docs/guide.md", "frontend/app.tsx"))
	if decision.Fallback || decision.Label != "scoped:frontend,docs" {
		t.Fatalf("decision = %+v", decision)
	}
	wantRequired := []SelectedScope{
		{Name: "frontend", Command: []string{"npm", "test", "--silent"}},
		{Name: "docs", Command: []string{"markdownlint", "docs"}},
	}
	if !reflect.DeepEqual(decision.Required, wantRequired) {
		t.Fatalf("required = %+v, want %+v", decision.Required, wantRequired)
	}
	wantCommands := [][]string{{"npm", "test", "--silent"}, {"markdownlint", "docs"}}
	if !reflect.DeepEqual(decision.Commands, wantCommands) {
		t.Fatalf("commands = %+v", decision.Commands)
	}
	if len(decision.Skipped) != 1 || decision.Skipped[0].Name != "backend" {
		t.Fatalf("skipped = %+v", decision.Skipped)
	}
}

func TestSelectScopesOptionalNoTestPaths(t *testing.T) {
	input := scopedInput("README.md")
	input.AllowNoTests = true
	input.NoTestPaths = []string{"*.md", "docs/**"}
	decision := SelectScopes(input)
	if !decision.Active || decision.Fallback || !decision.NoTestsAllowed {
		t.Fatalf("decision = %+v", decision)
	}
	if decision.Label != "scoped:docs-only" || len(decision.Commands) != 0 || len(decision.Required) != 0 {
		t.Fatalf("decision = %+v", decision)
	}
	if len(decision.Skipped) != 3 {
		t.Fatalf("skipped = %+v", decision.Skipped)
	}

	// no_test_paths without explicit allow_no_tests must fall back to full.
	disabled := scopedInput("README.md")
	disabled.NoTestPaths = []string{"*.md"}
	if decision := SelectScopes(disabled); !decision.Fallback || decision.Label != "" {
		t.Fatalf("no_test_paths without opt-in must fall back: %+v", decision)
	}

	// Allowed no-test docs mixed with a real scope only requires that scope.
	mixed := scopedInput("README.md", "frontend/app.tsx")
	mixed.AllowNoTests = true
	mixed.NoTestPaths = []string{"*.md"}
	decision = SelectScopes(mixed)
	if decision.Fallback || decision.Label != "scoped:frontend" || len(decision.Commands) != 1 {
		t.Fatalf("mixed decision = %+v", decision)
	}
}

func TestSelectScopesRuleAllowNoTestsYieldsZeroCommands(t *testing.T) {
	input := ScopeInput{
		Configured: true,
		ChangeOK:   true,
		Rules: []ScopeRule{
			{Name: "assets", Paths: []string{"assets/**"}, AllowNoTests: true},
		},
		Changes: []string{"assets/logo.png"},
	}
	decision := SelectScopes(input)
	if decision.Fallback || !decision.NoTestsAllowed || len(decision.Commands) != 0 {
		t.Fatalf("decision = %+v", decision)
	}
	if decision.Label != "scoped:assets" {
		t.Fatalf("label = %q", decision.Label)
	}
}

func TestSelectScopesFailsClosedOnUnmatchedAndMissingChanges(t *testing.T) {
	cases := []struct {
		name   string
		input  ScopeInput
		needle string
	}{
		{"empty-changes", scopedInput(), "no changed"},
		{"missing-change-list", ScopeInput{Configured: true, Rules: scopeRules(), Changes: []string{"frontend/app.tsx"}, ChangeOK: false}, "cannot confirm changed paths"},
		{"unmatched-file", scopedInput("frontend/app.tsx", "tools/script.sh"), "unmatched changed path: tools/script.sh"},
		{"shared-dfs-config", scopedInput(".dfs.toml"), ".dfs.toml"},
		{"shared-go-mod", scopedInput("go.mod"), "go.mod"},
		{"shared-go-sum", scopedInput("go.sum"), "go.sum"},
		{"shared-go-work", scopedInput("go.work"), "go.work"},
		{"shared-pyproject", scopedInput("pyproject.toml"), "pyproject.toml"},
		{"shared-package-json", scopedInput("package.json"), "package.json"},
		{"shared-workflow", scopedInput(".github/workflows/ci.yml"), ".github/workflows/ci.yml"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			decision := SelectScopes(item.input)
			if !decision.Fallback || decision.Label != "" {
				t.Fatalf("expected fallback, got %+v", decision)
			}
			if !strings.Contains(decision.FallbackReason, item.needle) {
				t.Fatalf("reason %q lacks %q", decision.FallbackReason, item.needle)
			}
		})
	}

	userShared := scopedInput("shared/types.ts")
	userShared.SharedPaths = []string{"shared/**"}
	if decision := SelectScopes(userShared); !decision.Fallback || !strings.Contains(decision.FallbackReason, "shared/types.ts") {
		t.Fatalf("user shared path must fall back: %+v", decision)
	}
}

func TestSelectScopesRenameAndDeletePathsFailClosed(t *testing.T) {
	// Rename old backend -> new frontend: both paths trigger their suites (union).
	decision := SelectScopes(scopedInput("frontend/app.tsx", "backend/old.go"))
	if decision.Fallback || decision.Label != "scoped:frontend,backend" {
		t.Fatalf("rename union = %+v", decision)
	}
	// Rename old unmatched -> new frontend must fall back to full.
	decision = SelectScopes(scopedInput("frontend/app.tsx", "legacy/old.go"))
	if !decision.Fallback || !strings.Contains(decision.FallbackReason, "legacy/old.go") {
		t.Fatalf("rename unmatched old = %+v", decision)
	}
	// Deleted backend file requires the backend suite.
	decision = SelectScopes(scopedInput("backend/deleted.go"))
	if decision.Fallback || decision.Label != "scoped:backend" {
		t.Fatalf("deleted backend = %+v", decision)
	}
}

type spyMatcher struct {
	calls []string
}

func (m *spyMatcher) Match(pattern, path string) bool {
	m.calls = append(m.calls, pattern+"|"+path)
	return pattern == "ignored/**" && path == "special/file.txt"
}

func TestSelectScopesUsesInjectedPathMatcher(t *testing.T) {
	matcher := &spyMatcher{}
	decision := SelectScopes(ScopeInput{
		Configured: true,
		ChangeOK:   true,
		Rules: []ScopeRule{
			{Name: "custom", Paths: []string{"ignored/**"}, Command: []string{"true"}},
		},
		Changes: []string{"special/file.txt"},
		Matcher: matcher,
	})
	if decision.Fallback || decision.Label != "scoped:custom" {
		t.Fatalf("decision = %+v", decision)
	}
	if len(matcher.calls) == 0 {
		t.Fatal("injected matcher was not called")
	}
}
