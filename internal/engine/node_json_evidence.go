package engine

import (
	"bytes"
	"encoding/json"
	"strings"
)

// NodeFileEvidence summarizes positive/failure evidence for one Vitest or Jest test file.
type NodeFileEvidence struct {
	File   string
	Passed int
	Failed int
	OK     bool
}

// NodeJSONEvidence is the normalized result parsed from a Vitest or Jest JSON report.
type NodeJSONEvidence struct {
	Success     bool
	TotalPassed int
	TotalFailed int
	Files       map[string]NodeFileEvidence
}

type nodeJSONReport struct {
	Success             *bool                `json:"success"`
	NumPassedTests      *int                 `json:"numPassedTests"`
	NumFailedTests      *int                 `json:"numFailedTests"`
	NumFailedTestSuites *int                 `json:"numFailedTestSuites"`
	TestResults         []nodeJSONFileResult `json:"testResults"`
}

type nodeJSONFileResult struct {
	Name             string `json:"name"`
	TestFilePath     string `json:"testFilePath"`
	Status           string `json:"status"`
	NumPassingTests  *int   `json:"numPassingTests"`
	NumFailingTests  *int   `json:"numFailingTests"`
	AssertionResults []struct {
		Status string `json:"status"`
	} `json:"assertionResults"`
}

// ParseNodeJSONReport parses the shared Jest/Vitest JSON reporter output (#104).
// It fails closed on malformed, missing, empty, or inconsistent report payloads.
func ParseNodeJSONReport(raw []byte) (NodeJSONEvidence, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return NodeJSONEvidence{}, false
	}
	var report nodeJSONReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return NodeJSONEvidence{}, false
	}
	if report.Success == nil || len(report.TestResults) == 0 {
		return NodeJSONEvidence{}, false
	}
	files := make(map[string]NodeFileEvidence, len(report.TestResults))
	sumPassed := 0
	sumFailed := 0
	allFilesOK := true

	for _, entry := range report.TestResults {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = strings.TrimSpace(entry.TestFilePath)
		}
		name = strings.ReplaceAll(name, "\\", "/")
		if name == "" {
			return NodeJSONEvidence{}, false
		}
		status := strings.ToLower(strings.TrimSpace(entry.Status))
		if status == "" {
			return NodeJSONEvidence{}, false
		}
		var passed, failed int
		if entry.NumPassingTests != nil {
			passed = *entry.NumPassingTests
			if passed < 0 {
				return NodeJSONEvidence{}, false
			}
			if entry.NumFailingTests != nil {
				failed = *entry.NumFailingTests
				if failed < 0 {
					return NodeJSONEvidence{}, false
				}
			} else {
				for _, assertion := range entry.AssertionResults {
					if strings.EqualFold(assertion.Status, "failed") {
						failed++
					}
				}
			}
		} else {
			for _, assertion := range entry.AssertionResults {
				switch strings.ToLower(strings.TrimSpace(assertion.Status)) {
				case "passed":
					passed++
				case "failed":
					failed++
				}
			}
		}
		fileOK := (status == "passed" || status == "focused") && failed == 0
		if !fileOK {
			allFilesOK = false
		}
		if prev, exists := files[name]; exists {
			files[name] = NodeFileEvidence{
				File:   name,
				Passed: prev.Passed + passed,
				Failed: prev.Failed + failed,
				OK:     prev.OK && fileOK,
			}
		} else {
			files[name] = NodeFileEvidence{
				File:   name,
				Passed: passed,
				Failed: failed,
				OK:     fileOK,
			}
		}
		sumPassed += passed
		sumFailed += failed
	}

	totalPassed := sumPassed
	if report.NumPassedTests != nil {
		if *report.NumPassedTests < 0 {
			return NodeJSONEvidence{}, false
		}
		if sumPassed == 0 && *report.NumPassedTests > 0 {
			return NodeJSONEvidence{}, false
		}
		if *report.NumPassedTests < totalPassed {
			totalPassed = *report.NumPassedTests
		}
	}
	totalFailed := sumFailed
	if report.NumFailedTests != nil {
		if *report.NumFailedTests < 0 {
			return NodeJSONEvidence{}, false
		}
		if *report.NumFailedTests > totalFailed {
			totalFailed = *report.NumFailedTests
		}
	}
	success := *report.Success && allFilesOK && totalFailed == 0
	if report.NumFailedTestSuites != nil {
		if *report.NumFailedTestSuites < 0 {
			return NodeJSONEvidence{}, false
		}
		if *report.NumFailedTestSuites > 0 {
			success = false
		}
	}
	return NodeJSONEvidence{
		Success:     success,
		TotalPassed: totalPassed,
		TotalFailed: totalFailed,
		Files:       files,
	}, true
}

// NodeImpactCommandEligible verifies argv matches a strict canonical full-suite
// Vitest/Jest command without custom, partial-selection, or lifecycle-bypassing
// flags. For package-manager commands (npm/pnpm/yarn test), callers must use
// NodeCommandAllowlisted with the verified package.json ScriptMatched fact.
func NodeImpactCommandEligible(argv []string, adapter string) (bool, string) {
	return NodeCommandAllowlisted(argv, adapter, true)
}

// NodeCommandAllowlisted checks argv against the strict canonical full-suite
// allowlist for Vitest or Jest. Package-manager commands are permitted only
// when scriptMatched is true (and callers verify !info.Ambiguous).
func NodeCommandAllowlisted(argv []string, adapter string, scriptMatched bool) (bool, string) {
	if len(argv) == 0 {
		return false, "empty test command"
	}
	if adapter != "vitest" && adapter != "jest" {
		return false, "unsupported node impact adapter: " + adapter
	}
	head := baseLowerNoExt(argv[0])
	rest := argv[1:]

	switch head {
	case "npm":
		if !scriptMatched {
			return false, "package.json test script does not match a canonical full-suite " + adapter + " entry"
		}
		if len(rest) == 1 && rest[0] == "test" {
			return true, ""
		}
		if len(rest) == 2 && rest[0] == "test" && rest[1] == "--silent" {
			return true, ""
		}
		if len(rest) == 2 && rest[0] == "run" && rest[1] == "test" {
			return true, ""
		}
		if len(rest) == 3 && rest[0] == "run" && rest[1] == "test" && rest[2] == "--silent" {
			return true, ""
		}
		return false, "custom npm test arguments are not eligible for impact selection or caching"
	case "pnpm", "yarn":
		if !scriptMatched {
			return false, "package.json test script does not match a canonical full-suite " + adapter + " entry"
		}
		if len(rest) == 1 && rest[0] == "test" {
			return true, ""
		}
		return false, "custom " + head + " test arguments are not eligible for impact selection or caching"
	case "node":
		if len(rest) == 0 {
			return false, "empty node invocation"
		}
		scriptPath := strings.ReplaceAll(strings.TrimSpace(rest[0]), "\\", "/")
		for strings.HasPrefix(scriptPath, "./") {
			scriptPath = scriptPath[2:]
		}
		for _, seg := range strings.Split(scriptPath, "/") {
			if seg == ".." {
				return false, "node script path must not traverse parent directories"
			}
		}
		if !strings.HasPrefix(scriptPath, "node_modules/") && !strings.Contains(scriptPath, "/node_modules/") {
			return false, "node script must live under node_modules/ for canonical " + adapter + " impact/cache"
		}
		if baseLowerNoExt(scriptPath) != adapter {
			return false, "node script basename must match " + adapter + " runner"
		}
		return canonicalDirectRunnerArgs(rest[1:], adapter)
	default:
		if head == adapter {
			return canonicalDirectRunnerArgs(rest, adapter)
		}
		return false, "command is not a canonical " + adapter + " full-suite entry"
	}
}

func baseLowerNoExt(raw string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if idx := strings.LastIndex(norm, "/"); idx >= 0 {
		norm = norm[idx+1:]
	}
	norm = strings.ToLower(norm)
	for _, ext := range []string{".exe", ".cmd", ".bat", ".mjs", ".cjs", ".js"} {
		norm = strings.TrimSuffix(norm, ext)
	}
	return norm
}

func canonicalDirectRunnerArgs(args []string, adapter string) (bool, string) {
	if adapter == "vitest" {
		if len(args) == 1 && (args[0] == "run" || args[0] == "--run") {
			return true, ""
		}
		return false, "only canonical `vitest run` / `vitest --run` commands are eligible for impact selection or caching"
	}
	// Jest canonical full-suite invocations.
	if len(args) == 0 {
		return true, ""
	}
	if len(args) == 1 && args[0] == "--ci" {
		return true, ""
	}
	return false, "only canonical `jest` / `jest --ci` commands are eligible for impact selection or caching"
}
