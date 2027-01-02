package testplan

import (
	"fmt"
	"strings"
)

// GoModuleConstraint declares host platforms on which one Go module should run.
type GoModuleConstraint struct {
	Path      string
	Platforms []string
	Reason    string
}

// SkippedGoModule records one Go module excluded on the current host platform.
type SkippedGoModule struct {
	Path   string
	Reason string
}

// GoModuleFilterError reports a fail-closed [tests.go_modules] configuration error.
type GoModuleFilterError struct {
	Message string
	Action  string
}

func (e *GoModuleFilterError) Error() string {
	return e.Message
}

// PlatformMatches reports whether hostOS/hostArch matches a GOOS or GOOS/GOARCH spec.
func PlatformMatches(spec, hostOS, hostArch string) bool {
	if strings.Contains(spec, "/") {
		return spec == hostOS+"/"+hostArch
	}
	return spec == hostOS
}

// FilterGoModules partitions discovered Go module directories into active and
// platform-skipped slices using explicit constraints. Unmatched constraint paths
// and configurations that skip every discovered module fail closed.
func FilterGoModules(root string, discovered []string, rules []GoModuleConstraint, hostOS, hostArch string) ([]string, []SkippedGoModule, error) {
	if len(rules) == 0 {
		return discovered, nil, nil
	}
	rootResolved := resolve(root)
	discoveredRels := make([]string, len(discovered))
	discoveredSet := make(map[string]bool, len(discovered))
	for i, dir := range discovered {
		resolvedDir := resolve(dir)
		rel := "."
		if resolvedDir != rootResolved {
			rel = relPosix(rootResolved, resolvedDir)
		}
		discoveredRels[i] = rel
		discoveredSet[rel] = true
	}

	ruleByPath := make(map[string]GoModuleConstraint, len(rules))
	for _, rule := range rules {
		if !discoveredSet[rule.Path] {
			return nil, nil, &GoModuleFilterError{
				Message: fmt.Sprintf("[tests.go_modules] path %q does not match any discovered Go module", rule.Path),
				Action:  "update [[tests.go_modules]] in .dfs.toml to match an existing module directory containing go.mod.",
			}
		}
		ruleByPath[rule.Path] = rule
	}

	active := make([]string, 0, len(discovered))
	var skipped []SkippedGoModule
	for i, dir := range discovered {
		rel := discoveredRels[i]
		rule, hasRule := ruleByPath[rel]
		if !hasRule {
			active = append(active, dir)
			continue
		}
		matched := false
		for _, spec := range rule.Platforms {
			if PlatformMatches(spec, hostOS, hostArch) {
				matched = true
				break
			}
		}
		if matched {
			active = append(active, dir)
			continue
		}
		reason := fmt.Sprintf("requires %s (host=%s/%s)", strings.Join(rule.Platforms, "|"), hostOS, hostArch)
		if trimmed := strings.TrimSpace(rule.Reason); trimmed != "" {
			reason = trimmed + "; " + reason
		}
		skipped = append(skipped, SkippedGoModule{
			Path:   rel,
			Reason: reason,
		})
	}
	if len(active) == 0 && len(discovered) > 0 {
		return nil, nil, &GoModuleFilterError{
			Message: fmt.Sprintf("all %d Go module(s) were skipped by [tests.go_modules] on %s/%s; cannot verify zero modules", len(discovered), hostOS, hostArch),
			Action:  "run on a supported platform or adjust [[tests.go_modules]] in .dfs.toml.",
		}
	}
	return active, skipped, nil
}
