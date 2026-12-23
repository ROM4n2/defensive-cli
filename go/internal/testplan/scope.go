package testplan

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/ROM4n2/defensive-cli/go/internal/gate"
)

// PathMatcher reports whether a repo-relative slash path matches a glob pattern.
type PathMatcher interface {
	Match(pattern, path string) bool
}

type globPathMatcher struct {
	compiled map[string]*regexp.Regexp
}

func (m *globPathMatcher) Match(pattern, path string) bool {
	if m.compiled == nil {
		m.compiled = make(map[string]*regexp.Regexp)
	}
	expression, ok := m.compiled[pattern]
	if !ok {
		expression, _ = regexp.Compile("^" + gate.GlobToRegex(pattern) + "$")
		m.compiled[pattern] = expression
	}
	return expression != nil && expression.MatchString(path)
}

// DefaultSharedPaths always force a full run when modified.
var DefaultSharedPaths = []string{
	".dfs.toml",
	"go.mod",
	"go.sum",
	"go.work",
	"pyproject.toml",
	"package.json",
	".github/workflows/**",
}

const (
	ScopeLabelPrefix = "scoped:"
	DocsOnlyLabel    = ScopeLabelPrefix + "docs-only"
)

type ScopeRule struct {
	Name         string
	Paths        []string
	Command      []string
	AllowNoTests bool
}

type ScopeInput struct {
	Configured   bool
	AllowNoTests bool
	NoTestPaths  []string
	SharedPaths  []string
	Rules        []ScopeRule
	Changes      []string
	ChangeOK     bool
	Matcher      PathMatcher
}

type SelectedScope struct {
	Name    string
	Command []string
}

type SkippedScope struct {
	Name   string
	Reason string
}

type ScopeDecision struct {
	Active         bool
	Fallback       bool
	FallbackReason string
	Required       []SelectedScope
	Skipped        []SkippedScope
	Commands       [][]string
	NoTestsAllowed bool
	Label          string
}

func scopeFallback(reason string) ScopeDecision {
	return ScopeDecision{Fallback: true, FallbackReason: reason}
}

func matchesAny(matcher PathMatcher, patterns []string, path string) bool {
	for _, pattern := range patterns {
		if matcher.Match(pattern, path) {
			return true
		}
	}
	return false
}

func normalizeChange(path string) string {
	normalized := strings.ReplaceAll(path, "\\", "/")
	for strings.HasPrefix(normalized, "./") {
		normalized = normalized[2:]
	}
	return normalized
}

// SelectScopes is a pure, fail-closed decision: any unknown, shared or
// unconfirmable change falls back to the full suite.
func SelectScopes(input ScopeInput) ScopeDecision {
	if !input.Configured {
		return ScopeDecision{}
	}
	if !input.ChangeOK {
		return scopeFallback("cannot confirm changed paths")
	}
	if len(input.Changes) == 0 {
		return scopeFallback("no changed paths")
	}
	matcher := input.Matcher
	if matcher == nil {
		matcher = &globPathMatcher{}
	}
	shared := make([]string, 0, len(DefaultSharedPaths)+len(input.SharedPaths))
	shared = append(shared, DefaultSharedPaths...)
	shared = append(shared, input.SharedPaths...)

	matched := make([]bool, len(input.Rules))
	for _, raw := range input.Changes {
		path := normalizeChange(raw)
		if path == "" {
			return scopeFallback("empty changed path")
		}
		if matchesAny(matcher, shared, path) {
			return scopeFallback("shared path changed: " + path)
		}
		matchedRule := false
		for index, rule := range input.Rules {
			if matchesAny(matcher, rule.Paths, path) {
				matched[index] = true
				matchedRule = true
			}
		}
		if matchedRule {
			continue
		}
		if input.AllowNoTests && len(input.NoTestPaths) > 0 && matchesAny(matcher, input.NoTestPaths, path) {
			continue
		}
		return scopeFallback("unmatched changed path: " + path)
	}

	decision := ScopeDecision{Active: true}
	for index, rule := range input.Rules {
		if !matched[index] {
			decision.Skipped = append(decision.Skipped, SkippedScope{
				Name: rule.Name, Reason: "no changed paths match",
			})
			continue
		}
		if len(rule.Command) == 0 && !rule.AllowNoTests {
			return scopeFallback(fmt.Sprintf("scope %q has no command", rule.Name))
		}
		command := append([]string(nil), rule.Command...)
		decision.Required = append(decision.Required, SelectedScope{Name: rule.Name, Command: command})
		if len(command) > 0 {
			decision.Commands = append(decision.Commands, append([]string(nil), command...))
		}
	}
	if len(decision.Required) == 0 {
		decision.NoTestsAllowed = true
		decision.Label = DocsOnlyLabel
		return decision
	}
	names := make([]string, 0, len(decision.Required))
	for _, scope := range decision.Required {
		names = append(names, scope.Name)
	}
	decision.Label = ScopeLabelPrefix + strings.Join(names, ",")
	if len(decision.Commands) == 0 {
		decision.NoTestsAllowed = true
	}
	return decision
}
