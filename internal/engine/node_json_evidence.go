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
		fileOK := status == "passed" && failed == 0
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
	if report.NumFailedTests != nil && *report.NumFailedTests > totalFailed {
		totalFailed = *report.NumFailedTests
	}
	success := *report.Success && allFilesOK && totalFailed == 0
	if report.NumFailedTestSuites != nil && *report.NumFailedTestSuites > 0 {
		success = false
	}
	return NodeJSONEvidence{
		Success:     success,
		TotalPassed: totalPassed,
		TotalFailed: totalFailed,
		Files:       files,
	}, true
}

var disallowedNodeImpactExactFlags = map[string]bool{
	"--passwithnotests":   true,
	"--pass-with-no-tests": true,
	"--watch":             true,
	"--watchall":          true,
	"--watch-all":         true,
	"--shard":             true,
	"-t":                  true,
	"--testnamepattern":   true,
	"--test-name-pattern": true,
	"--onlychanged":       true,
	"--only-changed":      true,
	"-o":                  true,
	"--changed":           true,
	"--changedsince":      true,
	"--changed-since":     true,
}

var disallowedNodeImpactPrefixes = []string{
	"--passwithnotests=",
	"--pass-with-no-tests=",
	"--watch=",
	"--watchall=",
	"--watch-all=",
	"--shard=",
	"--testnamepattern=",
	"--test-name-pattern=",
	"--onlychanged=",
	"--only-changed=",
	"--changed=",
	"--changedsince=",
	"--changed-since=",
	"-t=",
}

// NodeImpactCommandEligible rejects unsafe or partial-selection flags that would
// weaken fail-closed Vitest/Jest impact execution.
func NodeImpactCommandEligible(argv []string, adapter string) (bool, string) {
	if len(argv) == 0 {
		return false, "empty test command"
	}
	if adapter != "vitest" && adapter != "jest" {
		return false, "unsupported node impact adapter: " + adapter
	}
	for _, raw := range argv[1:] {
		if raw == "--" {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(raw))
		if disallowedNodeImpactExactFlags[lower] {
			return false, "command contains disallowed flag for impact selection: " + raw
		}
		for _, prefix := range disallowedNodeImpactPrefixes {
			if strings.HasPrefix(lower, prefix) {
				return false, "command contains disallowed flag for impact selection: " + raw
			}
		}
	}
	return true, ""
}
