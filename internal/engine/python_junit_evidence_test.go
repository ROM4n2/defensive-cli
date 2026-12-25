package engine

import "testing"

func TestParsePytestJUnitXML(t *testing.T) {
	validSingle := `<?xml version="1.0" encoding="utf-8"?>
<testsuite name="pytest" errors="0" failures="0" skipped="1" tests="3" time="0.12">
  <testcase classname="tests.test_math" name="test_add" time="0.01" />
  <testcase classname="tests.test_math" name="test_sub" time="0.01" />
  <testcase classname="tests.test_text" name="test_skip" time="0.00">
    <skipped type="pytest.skip" message="skip" />
  </testcase>
</testsuite>`
	ev, ok := ParsePytestJUnitXML([]byte(validSingle))
	if !ok || !ev.Success || ev.TotalPassed != 2 || ev.TotalFailed != 0 || ev.TotalSkipped != 1 {
		t.Fatalf("unexpected single testsuite evidence: ok=%v ev=%+v", ok, ev)
	}
	if ev.Classes["tests.test_math"].Passed != 2 || ev.Classes["tests.test_text"].Passed != 0 {
		t.Fatalf("unexpected class breakdown: %+v", ev.Classes)
	}

	validMulti := `<?xml version="1.0" encoding="utf-8"?>
<testsuites>
  <testsuite name="pytest" errors="0" failures="0" skipped="0" tests="1" file="tests/test_a.py">
    <testcase classname="tests.test_a" name="test_ok" file="tests/test_a.py" time="0.01" />
  </testsuite>
</testsuites>`
	evMulti, ok := ParsePytestJUnitXML([]byte(validMulti))
	if !ok || !evMulti.Success || evMulti.TotalPassed != 1 || evMulti.Files["tests/test_a.py"].Passed != 1 {
		t.Fatalf("unexpected multi testsuite evidence: ok=%v ev=%+v", ok, evMulti)
	}

	failed := `<?xml version="1.0" encoding="utf-8"?>
<testsuite name="pytest" errors="0" failures="1" skipped="0" tests="2">
  <testcase classname="tests.test_math" name="test_add" />
  <testcase classname="tests.test_math" name="test_bad"><failure message="boom">assert 1==2</failure></testcase>
</testsuite>`
	evFail, ok := ParsePytestJUnitXML([]byte(failed))
	if !ok || evFail.Success || evFail.TotalFailed != 1 || evFail.Classes["tests.test_math"].OK {
		t.Fatalf("expected failure evidence, got ok=%v ev=%+v", ok, evFail)
	}

	errored := `<?xml version="1.0" encoding="utf-8"?>
<testsuite name="pytest" errors="1" failures="0" skipped="0" tests="1">
  <testcase classname="tests.test_math" name="test_err"><error message="err" /></testcase>
</testsuite>`
	evErr, ok := ParsePytestJUnitXML([]byte(errored))
	if !ok || evErr.Success || evErr.TotalFailed != 1 {
		t.Fatalf("expected error evidence, got ok=%v ev=%+v", ok, evErr)
	}

	// Skipped-only yields TotalPassed == 0 (#104).
	skippedOnly := `<?xml version="1.0" encoding="utf-8"?>
<testsuite name="pytest" errors="0" failures="0" skipped="1" tests="1">
  <testcase classname="tests.test_math" name="test_s"><skipped /></testcase>
</testsuite>`
	evSkip, ok := ParsePytestJUnitXML([]byte(skippedOnly))
	if !ok || evSkip.TotalPassed != 0 {
		t.Fatalf("expected zero passed for skipped-only, got ok=%v ev=%+v", ok, evSkip)
	}

	for _, bad := range []string{
		"",
		"<not-xml",
		`<other />`,
		`<testsuite name="pytest" errors="0" failures="0" skipped="0" tests="0"></testsuite>`,
		`<testsuite name="pytest" errors="0" failures="0" skipped="0" tests="1"><testcase classname="" name="t"/></testsuite>`,
	} {
		if _, ok := ParsePytestJUnitXML([]byte(bad)); ok {
			t.Fatalf("expected malformed/empty XML %q to fail closed", bad)
		}
	}
}

func TestPythonCommandAllowlisted(t *testing.T) {
	allowed := [][]string{
		{"pytest"},
		{"pytest", "-q"},
		{"pytest", "-v", "-ra", "--tb=short"},
		{"py.test", "-q"},
		{"python", "-m", "pytest", "-q"},
		{"python3", "-m", "pytest"},
		{".venv/Scripts/pytest.exe", "-q"},
		{".venv/bin/pytest", "-q", "--no-header"},
	}
	for _, argv := range allowed {
		if ok, reason := PythonCommandAllowlisted(argv); !ok {
			t.Fatalf("expected %v allowed, got reason=%q", argv, reason)
		}
	}
	rejected := [][]string{
		nil,
		{"pytest", "-k", "math"},
		{"pytest", "-m", "slow"},
		{"pytest", "--lf"},
		{"pytest", "--last-failed"},
		{"pytest", "--ff"},
		{"pytest", "-x"},
		{"pytest", "--maxfail=1"},
		{"pytest", "--collect-only"},
		{"pytest", "--co"},
		{"pytest", "--junitxml=out.xml"},
		{"pytest", "--ignore=tests/slow"},
		{"pytest", "--deselect=tests/test_a.py::test_x"},
		{"pytest", "-n", "auto"},
		{"pytest", "tests/test_math.py"},
		{"pytest", "--tb", "--lf"},
		{"pytest", "--color", "-k"},
		{"pytest", "-o", "addopts=-k foo"},
		{"python", "scripts/run_tests.py"},
		{"go", "test", "./..."},
	}
	for _, argv := range rejected {
		if ok, _ := PythonCommandAllowlisted(argv); ok {
			t.Fatalf("expected %v rejected", argv)
		}
	}
}
