package engine

import (
	"testing"
)

func TestParseNodeJSONReport(t *testing.T) {
	t.Run("vitest-valid-pass", func(t *testing.T) {
		raw := []byte(`{
			"success": true,
			"numPassedTests": 3,
			"numFailedTests": 0,
			"numFailedTestSuites": 0,
			"testResults": [
				{
					"name": "src/a.test.ts",
					"status": "passed",
					"assertionResults": [{"status": "passed"}, {"status": "passed"}]
				},
				{
					"name": "src\\b.test.ts",
					"status": "passed",
					"assertionResults": [{"status": "passed"}]
				}
			]
		}`)
		ev, ok := ParseNodeJSONReport(raw)
		if !ok || !ev.Success || ev.TotalPassed != 3 || ev.TotalFailed != 0 {
			t.Fatalf("unexpected evidence: ok=%v ev=%+v", ok, ev)
		}
		if len(ev.Files) != 2 || !ev.Files["src/a.test.ts"].OK || ev.Files["src/a.test.ts"].Passed != 2 {
			t.Fatalf("unexpected a.test.ts: %+v", ev.Files)
		}
		if !ev.Files["src/b.test.ts"].OK || ev.Files["src/b.test.ts"].Passed != 1 {
			t.Fatalf("unexpected b.test.ts: %+v", ev.Files)
		}
	})

	t.Run("jest-valid-pass", func(t *testing.T) {
		raw := []byte(`{
			"success": true,
			"numPassedTests": 4,
			"numFailedTests": 0,
			"testResults": [
				{"testFilePath": "src/math.test.js", "status": "passed", "numPassingTests": 4, "numFailingTests": 0}
			]
		}`)
		ev, ok := ParseNodeJSONReport(raw)
		if !ok || !ev.Success || ev.TotalPassed != 4 {
			t.Fatalf("unexpected jest evidence: ok=%v ev=%+v", ok, ev)
		}
		f := ev.Files["src/math.test.js"]
		if !f.OK || f.Passed != 4 || f.Failed != 0 {
			t.Fatalf("unexpected file evidence: %+v", f)
		}
	})

	t.Run("failed-suite-preserves-file-failure", func(t *testing.T) {
		raw := []byte(`{
			"success": false,
			"numPassedTests": 1,
			"numFailedTests": 1,
			"numFailedTestSuites": 1,
			"testResults": [
				{"name": "src/pass.test.ts", "status": "passed", "assertionResults": [{"status": "passed"}]},
				{"name": "src/fail.test.ts", "status": "failed", "assertionResults": [{"status": "failed"}]}
			]
		}`)
		ev, ok := ParseNodeJSONReport(raw)
		if !ok || ev.Success || ev.TotalFailed != 1 {
			t.Fatalf("expected parsed failure: ok=%v ev=%+v", ok, ev)
		}
		if ev.Files["src/fail.test.ts"].OK || ev.Files["src/fail.test.ts"].Failed != 1 {
			t.Fatalf("expected failed file state: %+v", ev.Files["src/fail.test.ts"])
		}
	})

	t.Run("zero-passed-report", func(t *testing.T) {
		raw := []byte(`{
			"success": true,
			"numPassedTests": 0,
			"numFailedTests": 0,
			"testResults": [
				{"name": "src/empty.test.ts", "status": "passed", "assertionResults": []}
			]
		}`)
		ev, ok := ParseNodeJSONReport(raw)
		if !ok || ev.TotalPassed != 0 || ev.Files["src/empty.test.ts"].Passed != 0 {
			t.Fatalf("expected zero passed evidence: ok=%v ev=%+v", ok, ev)
		}
	})

	t.Run("jest-focused-with-pass-and-all-skipped", func(t *testing.T) {
		focusedPass := []byte(`{
			"success": true,
			"numPassedTests": 3,
			"numFailedTests": 0,
			"numFailedTestSuites": 0,
			"testResults": [
				{
					"name": "src/math.test.js",
					"status": "focused",
					"assertionResults": [
						{"status": "passed"},
						{"status": "passed"},
						{"status": "passed"},
						{"status": "pending"}
					]
				}
			]
		}`)
		ev, ok := ParseNodeJSONReport(focusedPass)
		if !ok || !ev.Success || ev.TotalPassed != 3 || !ev.Files["src/math.test.js"].OK || ev.Files["src/math.test.js"].Passed != 3 {
			t.Fatalf("expected Jest focused status with passing tests to succeed: ok=%v ev=%+v", ok, ev)
		}
		focusedAllSkip := []byte(`{
			"success": true,
			"numPassedTests": 0,
			"numFailedTests": 0,
			"testResults": [
				{
					"name": "src/skip.test.js",
					"status": "focused",
					"assertionResults": [{"status": "pending"}]
				}
			]
		}`)
		evSkip, okSkip := ParseNodeJSONReport(focusedAllSkip)
		if !okSkip || evSkip.TotalPassed != 0 || evSkip.Files["src/skip.test.js"].Passed != 0 {
			t.Fatalf("focused file with 0 passed must still report 0 passed for #104 block: ok=%v ev=%+v", okSkip, evSkip)
		}
	})

	t.Run("malformed-and-incomplete-reports-fail-closed", func(t *testing.T) {
		for _, raw := range [][]byte{
			nil,
			[]byte("   "),
			[]byte("{bad json"),
			[]byte(`{"numPassedTests": 2, "testResults": [{"name": "a.test.ts", "status": "passed", "numPassingTests": 2}]}`),
			[]byte(`{"success": true, "numPassedTests": 0, "testResults": []}`),
			[]byte(`{"success": true, "numPassedTests": 1, "testResults": [{"status": "passed", "numPassingTests": 1}]}`),
			[]byte(`{"success": true, "numPassedTests": 5, "testResults": [{"name": "a.test.ts", "status": "passed", "numPassingTests": 0}]}`),
			[]byte(`{"success": true, "numPassedTests": 1, "testResults": [{"name": "a.test.ts", "numPassingTests": 1}]}`),
			[]byte(`{"success": true, "numPassedTests": 1, "numFailedTests": -1, "testResults": [{"name": "a.test.ts", "status": "passed", "numPassingTests": 1}]}`),
			[]byte(`{"success": true, "numPassedTests": 1, "numFailedTestSuites": -1, "testResults": [{"name": "a.test.ts", "status": "passed", "numPassingTests": 1}]}`),
		} {
			if ev, ok := ParseNodeJSONReport(raw); ok {
				t.Fatalf("expected fail-closed rejection for %s, got %+v", string(raw), ev)
			}
		}
	})
}

func TestEmptyRunReasonCoversDirectVitestAndJest(t *testing.T) {
	if got := For([]string{"npm.cmd", "test"}); got != "node" {
		t.Fatalf("For(npm.cmd) = %q, want node", got)
	}
	if reason := EmptyRunReason("vitest", "No test files found"); reason == "" {
		t.Fatal("expected non-empty reason for direct vitest zero tests")
	}
	if reason := EmptyRunReason("jest", "Tests: 0 passed, 0 total"); reason == "" {
		t.Fatal("expected non-empty reason for direct jest zero tests")
	}
	if reason := EmptyRunReason("vitest.cmd", "No tests found"); reason == "" {
		t.Fatal("expected non-empty reason for vitest.cmd zero tests")
	}
}

func TestNodeImpactCommandEligible(t *testing.T) {
	okVitest := [][]string{
		{"npm", "test"},
		{"npm", "test", "--silent"},
		{"npm", "run", "test"},
		{"pnpm", "test"},
		{"yarn", "test"},
		{"vitest", "run"},
		{"vitest", "--run"},
		{"node", "node_modules/vitest/vitest.mjs", "run"},
	}
	for _, argv := range okVitest {
		if ok, reason := NodeCommandAllowlisted(argv, "vitest", true); !ok {
			t.Fatalf("expected eligible vitest %v, got reason=%q", argv, reason)
		}
	}
	okJest := [][]string{
		{"npm", "test", "--silent"},
		{"jest"},
		{"jest", "--ci"},
		{"node", "node_modules/jest/jest.js", "--ci"},
	}
	for _, argv := range okJest {
		if ok, reason := NodeCommandAllowlisted(argv, "jest", true); !ok {
			t.Fatalf("expected eligible jest %v, got reason=%q", argv, reason)
		}
	}

	// Package-manager command MUST be rejected when scriptMatched is false.
	if ok, _ := NodeCommandAllowlisted([]string{"npm", "test", "--silent"}, "vitest", false); ok {
		t.Fatal("expected rejection when package.json test script did not match canonical entry")
	}

	rejectCases := [][]string{
		{},
		{"npm", "run", "test:integration"},
		{"node", "scripts/run-vitest-smoke.js", "run"},
		{"node", "tools/jest-subset.mjs"},
		{"node", "scripts/vitest.js", "run"},
		{"node", "node_modules/../scripts/vitest.js", "run"},
		{"vitest", "run", "--config", "vitest.e2e.ts"},
		{"vitest", "run", "--project", "unit"},
		{"vitest", "run", "--passWithNoTests"},
		{"vitest", "run", "--pass-with-no-tests"},
		{"vitest", "run", "--watch"},
		{"jest", "--runInBand"},
		{"jest", "--config", "jest.e2e.js"},
		{"jest", "--watchAll"},
		{"jest", "--shard=1/2"},
		{"vitest", "run", "--shard", "1/2"},
		{"jest", "-t", "only-one"},
		{"jest", "--testNamePattern=only-one"},
		{"vitest", "run", "--test-name-pattern", "only"},
		{"jest", "--onlyChanged"},
		{"jest", "-o"},
		{"vitest", "run", "--changed"},
		{"vitest", "run", "--changed=origin/main"},
		{"jest", "--changedSince=main"},
		{"npm", "test", "--", "--watch"},
	}
	for _, argv := range rejectCases {
		if ok, _ := NodeCommandAllowlisted(argv, "vitest", true); ok {
			t.Fatalf("expected vitest rejection for %v", argv)
		}
		if ok, _ := NodeCommandAllowlisted(argv, "jest", true); ok {
			t.Fatalf("expected jest rejection for %v", argv)
		}
	}

	if ok, _ := NodeImpactCommandEligible([]string{"npm", "test"}, "mocha"); ok {
		t.Fatal("expected rejection for unsupported adapter")
	}
}
