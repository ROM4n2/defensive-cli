package engine

import (
	"regexp"
	"strconv"
	"strings"
)

var nodeSummaryPass = regexp.MustCompile(`^\s*(?:ℹ\s+|#\s+)pass\s+([0-9]+)\s*$`)
var nodeSummaryTests = regexp.MustCompile(`^\s*(?:ℹ\s+|#\s+)tests\s+([0-9]+)\s*$`)
var nodeReporterANSI = regexp.MustCompile(`\x1b\[[0-9;]*m`)
var nodeSuiteSummary = regexp.MustCompile(`(?im)^[ \t]*Tests[ \t]*:?[ \t]+(.+)$`)
var nodePositiveSummary = regexp.MustCompile(`\b[1-9][0-9]* passed\b`)
var nodeNoTestsFound = regexp.MustCompile(`(?im)^[ \t]*No (?:test files|tests) found\b`)

func IsNodeTest(argv []string) bool {
	if len(argv) == 0 || For(argv) != "node" {
		return false
	}
	// For conflates npm/yarn/pnpm and node; direct node --test is the
	// runner with a known summary contract, unlike arbitrary test scripts.
	head := strings.ReplaceAll(argv[0], "\\", "/")
	head = head[strings.LastIndex(head, "/")+1:]
	if !strings.EqualFold(strings.TrimSuffix(strings.ToLower(head), ".exe"), "node") {
		return false
	}
	for _, arg := range argv[1:] {
		if arg == "--" {
			break
		}
		if arg == "--test" || arg == "--test=true" {
			return true
		}
	}
	return false
}

// NodePositiveEvidence accepts the native spec and TAP summary contracts.
// Both tests and pass totals must exist and agree; a custom/unknown reporter
// must be configured to produce evidence before a native run can sign.
func NodePositiveEvidence(output string) int {
	tests, passed := -1, -1
	for _, raw := range splitLines(output) {
		line := nodeReporterANSI.ReplaceAllString(raw, "")
		if m := nodeSummaryTests.FindStringSubmatch(line); m != nil {
			value, err := strconv.Atoi(m[1])
			if err != nil {
				return 0
			}
			tests = value
			passed = -1
		}
		if m := nodeSummaryPass.FindStringSubmatch(line); m != nil {
			value, err := strconv.Atoi(m[1])
			if err != nil {
				return 0
			}
			passed = value
		}
	}
	if passed > 0 && tests >= passed {
		return passed
	}
	return 0
}

func nodeExplicitZero(output string) bool {
	clean := nodeReporterANSI.ReplaceAllString(output, "")
	// npm scripts may call a native Node runner, or a Mocha/Jest/Vitest
	// reporter. Reject explicit zero/passless summaries, but do not infer
	// coverage from an opaque script's arbitrary output.
	foundNative := false
	for _, line := range splitLines(clean) {
		if nodeSummaryTests.MatchString(line) || nodeSummaryPass.MatchString(line) {
			foundNative = true
		}
	}
	if foundNative && NodePositiveEvidence(clean) == 0 {
		return true
	}
	summaries := nodeSuiteSummary.FindAllStringSubmatch(clean, -1)
	foundZero := nodeNoTestsFound.MatchString(clean)
	for _, summary := range summaries {
		line := summary[1]
		if nodePositiveSummary.MatchString(line) {
			return false
		}
		if strings.Contains(line, "no tests") || strings.Contains(line, "0 passed") || strings.Contains(line, "skipped") || strings.Contains(line, "todo") {
			foundZero = true
		}
	}
	return foundZero
}
