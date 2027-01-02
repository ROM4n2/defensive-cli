package config

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxGoModuleReasonRunes = 160

// GoModuleRule constrains an auto-discovered Go module to specific host platforms.
type GoModuleRule struct {
	Path      string
	Platforms []string
	Reason    string
}

var allowedGoModuleKeys = []string{"path", "platforms", "reason"}

var knownGOOS = map[string]bool{
	"aix":       true,
	"android":   true,
	"darwin":    true,
	"dragonfly": true,
	"freebsd":   true,
	"illumos":   true,
	"ios":       true,
	"js":        true,
	"linux":     true,
	"netbsd":    true,
	"openbsd":   true,
	"plan9":     true,
	"solaris":   true,
	"wasip1":    true,
	"windows":   true,
}

var knownGOARCH = map[string]bool{
	"386":      true,
	"amd64":    true,
	"arm":      true,
	"arm64":    true,
	"loong64":  true,
	"mips":     true,
	"mips64":   true,
	"mips64le": true,
	"mipsle":   true,
	"ppc64":    true,
	"ppc64le":  true,
	"riscv64":  true,
	"s390x":    true,
	"wasm":     true,
}

func decodeGoModules(tests map[string]any) ([]GoModuleRule, error) {
	value, ok := tests["go_modules"]
	if !ok || value == nil {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, configError("tests.go_modules must be an array of tables")
	}
	rules := make([]GoModuleRule, 0, len(items))
	seen := make(map[string]bool, len(items))
	for index, item := range items {
		prefix := fmt.Sprintf("tests.go_modules[%d]", index)
		raw, ok := item.(map[string]any)
		if !ok {
			return nil, configError("%s must be a table", prefix)
		}
		if unknown := unknownScopeKeys(raw, allowedGoModuleKeys); len(unknown) > 0 {
			return nil, unknownConfigError(
				"unknown key(s) in %s: %s (allowed: %s)",
				prefix, strings.Join(unknown, ", "), strings.Join(allowedGoModuleKeys, ", "),
			)
		}
		modPath, ok := raw["path"].(string)
		if !ok || strings.TrimSpace(modPath) == "" {
			return nil, configError("%s.path must be a non-empty string", prefix)
		}
		if err := validateGoModulePath(modPath, prefix+".path"); err != nil {
			return nil, err
		}
		if seen[modPath] {
			return nil, configError("duplicate module path in tests.go_modules: %s", modPath)
		}
		seen[modPath] = true

		platforms, present, err := asNonEmptyStrings(raw, "platforms", prefix+".platforms")
		if err != nil {
			return nil, err
		}
		if !present || len(platforms) == 0 {
			return nil, configError("%s.platforms must contain at least one platform", prefix)
		}
		deduped := make([]string, 0, len(platforms))
		seenPlatforms := make(map[string]bool, len(platforms))
		for pIndex, spec := range platforms {
			if err := validatePlatformSpec(spec, fmt.Sprintf("%s.platforms[%d]", prefix, pIndex)); err != nil {
				return nil, err
			}
			if !seenPlatforms[spec] {
				seenPlatforms[spec] = true
				deduped = append(deduped, spec)
			}
		}

		reason := ""
		if rawReason, hasReason := raw["reason"]; hasReason && rawReason != nil {
			text, ok := rawReason.(string)
			if !ok {
				return nil, configError("%s.reason must be a string", prefix)
			}
			if hasControlChar(text) {
				return nil, configError("%s.reason must not contain control characters", prefix)
			}
			if utf8.RuneCountInString(text) > maxGoModuleReasonRunes {
				return nil, configError("%s.reason must be at most %d characters", prefix, maxGoModuleReasonRunes)
			}
			reason = text
		}

		rules = append(rules, GoModuleRule{
			Path:      modPath,
			Platforms: deduped,
			Reason:    reason,
		})
	}
	return rules, nil
}

func validateGoModulePath(modPath, fullKey string) error {
	if hasControlChar(modPath) {
		return configError("%s must not contain control characters", fullKey)
	}
	if strings.Contains(modPath, `\`) {
		return configError("%s must use forward slashes", fullKey)
	}
	if strings.HasPrefix(modPath, "/") || (len(modPath) >= 2 && modPath[1] == ':') {
		return configError("%s must be a relative path", fullKey)
	}
	if strings.ContainsAny(modPath, "*?[]") {
		return configError("%s must be an exact module path without glob characters", fullKey)
	}
	if modPath == "." {
		return nil
	}
	for _, segment := range strings.Split(modPath, "/") {
		switch segment {
		case "":
			return configError("%s must be a normalized relative path", fullKey)
		case ".":
			return configError("%s must be a normalized relative path", fullKey)
		case "..":
			return configError("%s must stay inside the repository root", fullKey)
		}
	}
	return nil
}

func validatePlatformSpec(spec, fullKey string) error {
	goos, goarch, hasArch := strings.Cut(spec, "/")
	if !knownGOOS[goos] {
		return configError("%s has invalid GOOS %q", fullKey, goos)
	}
	if hasArch {
		if strings.Contains(goarch, "/") || !knownGOARCH[goarch] {
			return configError("%s has invalid GOOS/GOARCH %q", fullKey, spec)
		}
	}
	return nil
}
