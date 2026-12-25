// Package engine owns engine-specific command interpretation, empty-run detection and
// pytest spawn environment. It makes judgments from inputs only.
package engine

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

var (
	passedPattern        = regexp.MustCompile(`(\d+) passed`)
	skippedPattern       = regexp.MustCompile(`(\d+) (?:skipped|deselected|xfailed)`)
	zeroPassingNode      = regexp.MustCompile(`(?m)^\s*0 passing\b`)
	collectedOnlyPattern = regexp.MustCompile(`(?m)^\s*\d+ tests? collected(?: in [^\r\n]+)?\s*$`)
)

func For(command []string) string {
	if len(command) == 0 {
		return ""
	}
	head := strings.ToLower(path.Base(filepath.ToSlash(command[0])))
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		head = strings.TrimSuffix(head, ext)
	}
	switch head {
	case "npm", "yarn", "pnpm", "node":
		return "node"
	}
	if strings.Contains(head, "pytest") || strings.Contains(head, "py.test") {
		return "pytest"
	}
	if strings.HasPrefix(head, "python") && strings.Contains(strings.Join(command, " "), "pytest") {
		return "pytest"
	}
	return head
}

// NoPositiveEvidenceReason explains a zero-exit run that produced no provable test pass.
const NoPositiveEvidenceReason = "no positive test evidence"

// PositiveCount returns how many test passes one shard's output proves.
// Pytest requires a "N passed" count above zero; native Go requires completed
// Test/Example pass events, never package-only ok. Empty output is not positive evidence.
func PositiveCount(engineName, output string) int {
	switch engineName {
	case "pytest":
		match := passedPattern.FindStringSubmatch(output)
		if match == nil {
			return 0
		}
		count, err := strconv.Atoi(match[1])
		if err != nil || count <= 0 {
			return 0
		}
		return count
	case "go":
		return NativeGoEvidence(output).Passed
	}
	return 0
}

// PytestCollectOnly reports an explicit discovery-only request. Its native
// output can omit the collection summary under repeated quiet flags.
func PytestCollectOnly(argv []string) bool {
	if For(argv) != "pytest" {
		return false
	}
	for _, arg := range argv[1:] {
		if arg == "--" {
			break
		}
		switch arg {
		case "--collect-only", "--collectonly", "--co":
			return true
		}
	}
	return false
}

func EmptyRunReason(engineName, output string) string {
	if engineName == "pytest" {
		if strings.Contains(output, "no tests ran") || (collectedOnlyPattern.MatchString(output) && PositiveCount("pytest", output) == 0) {
			return "pytest collected nothing"
		}
		if match := passedPattern.FindStringSubmatch(output); match != nil {
			if count, err := strconv.Atoi(match[1]); err == nil && count == 0 {
				return "pytest reported 0 passed"
			}
		} else if skippedPattern.MatchString(output) {
			return "every collected test was skipped/deselected"
		}
		return ""
	}
	lines := splitLines(output)
	hasOK := false
	for _, line := range lines {
		if strings.HasPrefix(line, "ok ") {
			hasOK = true
			break
		}
	}
	if engineName == "go" {
		for _, line := range lines {
			if strings.HasPrefix(line, "FAIL") {
				return ""
			}
		}
		if !hasOK && strings.Contains(output, "[no test files]") {
			return "go test found no test files"
		}
		return ""
	}
	if engineName == "node" || engineName == "vitest" || engineName == "jest" || engineName == "vitest.cmd" || engineName == "jest.cmd" {
		if strings.Contains(output, "no test specified") || zeroPassingNode.MatchString(nodeReporterANSI.ReplaceAllString(output, "")) || nodeExplicitZero(output) {
			return "node test runner reported 0 passing"
		}
		return ""
	}
	for _, marker := range []string{"no tests ran", "[no test files]", "0 passing", "Ran 0 tests"} {
		if marker == "[no test files]" && hasOK {
			continue
		}
		if strings.Contains(output, marker) {
			return "engine reported '" + marker + "'"
		}
	}
	return ""
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	parts := strings.Split(normalized, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// SpawnEnv mirrors the old pytest environment: PYTHONDONTWRITEBYTECODE=1 and src/ on
// PYTHONPATH when a src-layout directory exists and is not already present.
func SpawnEnv(root string, command []string, baseEnv []string) []string {
	env := append([]string(nil), baseEnv...)
	if For(command) != "pytest" {
		return env
	}
	env = setEnv(env, "PYTHONDONTWRITEBYTECODE", "1")
	src := filepath.Join(root, "src")
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		return env
	}
	srcReal := resolvePath(src)
	existing := getEnv(env, "PYTHONPATH")
	for _, entry := range filepath.SplitList(existing) {
		if entry == "" {
			continue
		}
		candidate := entry
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(root, candidate)
		}
		if samePath(resolvePath(candidate), srcReal) {
			return env
		}
	}
	updated := srcReal
	if existing != "" {
		updated = existing + string(os.PathListSeparator) + srcReal
	}
	return setEnv(env, "PYTHONPATH", updated)
}

func resolvePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	return filepath.Clean(path)
}

func samePath(left, right string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func getEnv(env []string, key string) string {
	prefix := key + "="
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			return item[len(prefix):]
		}
	}
	return ""
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	result := make([]string, 0, len(env)+1)
	replaced := false
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			if !replaced {
				result = append(result, prefix+value)
				replaced = true
			}
			continue
		}
		result = append(result, item)
	}
	if !replaced {
		result = append(result, prefix+value)
	}
	return result
}
