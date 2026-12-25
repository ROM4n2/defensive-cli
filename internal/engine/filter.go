package engine

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ValidateFilterPattern rejects empty, control-character, or flag-like patterns
// so --filter can never inject arbitrary CLI flags into underlying test engines.
func ValidateFilterPattern(pattern string) error {
	if strings.TrimSpace(pattern) == "" {
		return fmt.Errorf("--filter requires a non-empty pattern")
	}
	if strings.HasPrefix(pattern, "-") {
		return fmt.Errorf("--filter pattern %q must not start with '-'", pattern)
	}
	if strings.ContainsAny(pattern, "\x00\r\n") {
		return fmt.Errorf("--filter pattern must not contain NUL or newline characters")
	}
	return nil
}

// ApplyFilter injects the engine-appropriate test-name filter flags into argv.
// Unsupported/opaque commands and commands that already specify a filter flag
// fail closed with an error instead of guessing or silently overriding flags.
func ApplyFilter(argv []string, pattern, detectedNodeRunner string) ([]string, error) {
	if err := ValidateFilterPattern(pattern); err != nil {
		return nil, err
	}
	if len(argv) == 0 {
		return nil, fmt.Errorf("--filter is not supported for empty command")
	}
	if idx := goTestIndex(argv); idx >= 0 {
		return applyGoFilter(argv, idx, pattern)
	}
	eng := For(argv)
	if eng == "pytest" {
		return applyPytestFilter(argv, pattern)
	}
	if runner, isPkgScript := classifyNodeFilterTarget(argv, detectedNodeRunner); runner != "" {
		return applyNodeFilter(argv, runner, isPkgScript, pattern)
	}
	return nil, fmt.Errorf("--filter is not supported for command %q; run the native test tool directly", argv[0])
}

func applyGoFilter(argv []string, testIdx int, pattern string) ([]string, error) {
	for _, arg := range argv[testIdx+1:] {
		if arg == "-args" || arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if name == "run" || name == "test.run" {
			return nil, fmt.Errorf("command already specifies -%s; remove it or run go test directly", name)
		}
	}
	out := make([]string, 0, len(argv)+2)
	out = append(out, argv[:testIdx+1]...)
	out = append(out, "-run", pattern)
	out = append(out, argv[testIdx+1:]...)
	return out, nil
}

func applyPytestFilter(argv []string, pattern string) ([]string, error) {
	insertAt := len(argv)
	for i, arg := range argv[1:] {
		if arg == "--" {
			insertAt = i + 1
			break
		}
		if arg == "-k" || strings.HasPrefix(arg, "-k=") || (len(arg) > 2 && strings.HasPrefix(arg, "-k")) {
			return nil, fmt.Errorf("command already specifies -k; remove it or run pytest directly")
		}
	}
	out := make([]string, 0, len(argv)+2)
	out = append(out, argv[:insertAt]...)
	out = append(out, "-k", pattern)
	out = append(out, argv[insertAt:]...)
	return out, nil
}

func baseExecName(token string) string {
	name := strings.ToLower(path.Base(filepath.ToSlash(token)))
	for _, ext := range []string{".exe", ".cmd", ".bat", ".mjs", ".cjs", ".js"} {
		name = strings.TrimSuffix(name, ext)
	}
	return name
}

// classifyNodeFilterTarget returns (runner, isPackageManagerTestScript).
func classifyNodeFilterTarget(argv []string, detectedNodeRunner string) (string, bool) {
	head := baseExecName(argv[0])
	switch head {
	case "vitest":
		return "vitest", false
	case "jest":
		return "jest", false
	case "npx":
		if len(argv) >= 2 {
			sub := baseExecName(argv[1])
			if sub == "vitest" || sub == "jest" {
				return sub, false
			}
		}
	case "pnpm", "yarn":
		if len(argv) >= 3 && argv[1] == "exec" {
			sub := baseExecName(argv[2])
			if sub == "vitest" || sub == "jest" {
				return sub, false
			}
		}
		if len(argv) >= 2 && argv[1] == "test" {
			if detectedNodeRunner == "vitest" || detectedNodeRunner == "jest" || detectedNodeRunner == "node --test" {
				return detectedNodeRunner, true
			}
		}
	case "npm":
		if len(argv) >= 2 && argv[1] == "test" {
			if detectedNodeRunner == "vitest" || detectedNodeRunner == "jest" || detectedNodeRunner == "node --test" {
				return detectedNodeRunner, true
			}
		}
	case "node":
		if len(argv) >= 2 {
			if argv[1] == "--test" {
				return "node --test", false
			}
			sub := baseExecName(argv[1])
			if sub == "vitest" || sub == "jest" {
				return sub, false
			}
		}
	}
	return "", false
}

func hasNodeNameFilter(args []string, runner string) (string, bool) {
	for _, arg := range args {
		if runner == "node --test" {
			if arg == "--test-name-pattern" || strings.HasPrefix(arg, "--test-name-pattern=") {
				return "--test-name-pattern", true
			}
			continue
		}
		if arg == "-t" || strings.HasPrefix(arg, "-t=") || arg == "--testNamePattern" || strings.HasPrefix(arg, "--testNamePattern=") {
			return "-t/--testNamePattern", true
		}
	}
	return "", false
}

func applyNodeFilter(argv []string, runner string, isPkgScript bool, pattern string) ([]string, error) {
	filterArgs := []string{"-t", pattern}
	if runner == "node --test" {
		filterArgs = []string{"--test-name-pattern=" + pattern}
	}
	if isPkgScript {
		ddIdx := slices.Index(argv, "--")
		checkArgs := argv[1:]
		if ddIdx >= 0 {
			checkArgs = argv[ddIdx+1:]
		}
		if flag, dup := hasNodeNameFilter(checkArgs, runner); dup {
			return nil, fmt.Errorf("command already specifies %s; remove it or run %s directly", flag, runner)
		}
		out := append([]string(nil), argv...)
		if baseExecName(argv[0]) == "npm" && ddIdx < 0 {
			out = append(out, "--")
		}
		return append(out, filterArgs...), nil
	}
	if runner == "node --test" {
		if flag, dup := hasNodeNameFilter(argv[2:], runner); dup {
			return nil, fmt.Errorf("command already specifies %s; remove it or run node --test directly", flag)
		}
		out := make([]string, 0, len(argv)+len(filterArgs))
		out = append(out, argv[:2]...)
		out = append(out, filterArgs...)
		out = append(out, argv[2:]...)
		return out, nil
	}
	insertAt := len(argv)
	for i, arg := range argv[1:] {
		if arg == "--" {
			insertAt = i + 1
			break
		}
	}
	if flag, dup := hasNodeNameFilter(argv[1:insertAt], runner); dup {
		return nil, fmt.Errorf("command already specifies %s; remove it or run %s directly", flag, runner)
	}
	out := make([]string, 0, len(argv)+len(filterArgs))
	out = append(out, argv[:insertAt]...)
	out = append(out, filterArgs...)
	out = append(out, argv[insertAt:]...)
	return out, nil
}
