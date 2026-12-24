// Package testplan owns test-scope planning: changed-test derivation, target
// validation and full-vs-targeted plan labels. It performs no Git or process I/O.
package testplan

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const forbiddenTargetChars = ";|&$><`\n\r\t"

type Change struct {
	Code string
	Rel  string
}

type TargetError struct {
	Message string
	Hint    string
}

func (e *TargetError) Error() string {
	return e.Message
}

const targetHint = "pass a path that exists in the repo, e.g. `dfs-cli run tests/test_api.py`."

func ValidateTarget(root, target, base string) (string, error) {
	if err := validateTargetSyntax(target); err != nil {
		return "", err
	}
	_, rel, err := resolveRepoTarget(root, target, target, base)
	if err != nil {
		return "", err
	}
	return rel, nil
}

func validateTargetSyntax(target string) error {
	if target == "" || strings.HasPrefix(target, "-") {
		return &TargetError{
			Message: fmt.Sprintf("invalid target %s: expected a test file, directory, or package path", pyRepr(target)),
			Hint:    targetHint,
		}
	}
	if strings.ContainsAny(target, forbiddenTargetChars) {
		return &TargetError{
			Message: fmt.Sprintf(
				"refusing target %s: shell metacharacters are not allowed; pass a plain path", pyRepr(target),
			),
			Hint: targetHint,
		}
	}
	return nil
}

func resolveRepoTarget(root, target, fsPart, base string) (string, string, error) {
	rootResolved := resolve(root)
	anchor := rootResolved
	if base != "" {
		anchor = resolve(base)
	}
	if fsPart == "" {
		fsPart = "."
	}
	if filepath.IsAbs(fsPart) || strings.HasPrefix(fsPart, "/") || strings.HasPrefix(fsPart, "\\") {
		return "", "", &TargetError{
			Message: fmt.Sprintf("refusing target %s: outside the repository root", pyRepr(target)),
			Hint:    targetHint,
		}
	}
	candidate := resolve(filepath.Join(anchor, filepath.FromSlash(fsPart)))
	rel, err := filepath.Rel(rootResolved, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", &TargetError{
			Message: fmt.Sprintf("refusing target %s: outside the repository root", pyRepr(target)),
			Hint:    targetHint,
		}
	}
	if _, err := os.Stat(candidate); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", &TargetError{
				Message: fmt.Sprintf("target %s does not exist relative to %s", pyRepr(target), anchor),
				Hint:    targetHint,
			}
		}
		return "", "", &TargetError{
			Message: fmt.Sprintf("target %s is not a valid path relative to %s", pyRepr(target), anchor),
			Hint:    targetHint,
		}
	}
	relSlash := filepath.ToSlash(rel)
	if relSlash == "." {
		relSlash = "."
	}
	return candidate, relSlash, nil
}

func resolve(value string) string {
	if absolute, err := filepath.Abs(value); err == nil {
		value = absolute
	}
	if resolved, err := filepath.EvalSymlinks(value); err == nil {
		value = resolved
	}
	return filepath.Clean(value)
}

// TargetBase returns the -C directory when it lies inside root, else root.
func TargetBase(explicit, root string) string {
	rootResolved := resolve(root)
	if explicit == "" {
		return rootResolved
	}
	candidate := resolve(explicit)
	rel, err := filepath.Rel(rootResolved, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rootResolved
	}
	return candidate
}

func ChangedTests(entries []Change, engineName string, isFile func(rel string) bool) []string {
	if engineName != "pytest" {
		return nil
	}
	targets := make([]string, 0)
	seen := make(map[string]bool)
	for _, entry := range entries {
		rel := entry.Rel
		name := path.Base(rel)
		matched := strings.HasPrefix(name, "test_") || strings.HasSuffix(name, "_test.py") ||
			strings.HasPrefix(rel, "tests/") || strings.HasPrefix(rel, "test/")
		if !matched || !strings.HasSuffix(rel, ".py") || !isFile(rel) {
			continue
		}
		if !seen[rel] {
			seen[rel] = true
			targets = append(targets, rel)
		}
	}
	sort.Strings(targets)
	if len(targets) > 5 {
		targets = targets[:5]
	}
	return targets
}

type Plan struct {
	Argv          []string
	Label         string
	RecordReceipt bool
}

func BarePlan(command, derived []string) Plan {
	argv := append([]string(nil), command...)
	label := "all"
	if len(derived) > 0 {
		argv = append(argv, derived...)
		label = strings.Join(derived, " ")
	}
	return Plan{Argv: argv, Label: label, RecordReceipt: true}
}

func TargetPlan(command []string, label string) Plan {
	argv := append([]string(nil), command...)
	argv = append(argv, label)
	return Plan{Argv: argv, Label: label, RecordReceipt: false}
}

// pyRepr matches Python repr() for the plain path strings accepted by target validation.
func pyRepr(value string) string {
	var out strings.Builder
	quote := byte('\'')
	if strings.Contains(value, "'") && !strings.Contains(value, "\"") {
		quote = '"'
	}
	out.WriteByte(quote)
	for _, char := range value {
		switch char {
		case '\\':
			out.WriteString(`\\`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if rune(quote) == char {
				out.WriteByte('\\')
				out.WriteRune(char)
			} else {
				out.WriteRune(char)
			}
		}
	}
	out.WriteByte(quote)
	return out.String()
}
