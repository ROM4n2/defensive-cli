package engine

import (
	"fmt"
	"strings"
)

func goTestExplicitVerbose(argv []string) bool {
	idx := goTestIndex(argv)
	if idx < 0 {
		return false
	}
	for _, arg := range argv[idx+1:] {
		if arg == "-args" || arg == "--" {
			break
		}
		if arg == "-v" || arg == "-v=true" || arg == "-test.v" || arg == "-test.v=true" {
			return true
		}
	}
	return false
}

// GoDisplayOutput reconstructs useful native text without streaming JSON or
// counting test events from rendered/logged strings. Successful non-verbose runs
// return a single compact O(1) summary line; failing non-verbose runs keep only
// build output, failing/unfinished packages, and failing/unfinished tests
// (plus ancestor subtests) alongside a one-line package count summary.
func GoDisplayOutput(argv []string, stdout string, success bool) string {
	verbose := goTestExplicitVerbose(argv)
	if success && !verbose {
		pkgs, ok := parseGoPackageEvents(stdout)
		if !ok {
			return "[NOTE] Go event output withheld: incomplete or invalid event stream\n"
		}
		total := len(pkgs)
		okCount, cachedCount, ranCount, noTestCount := 0, 0, 0, 0
		for _, p := range pkgs {
			if p.OK && p.Passed > 0 {
				okCount++
				if p.Cached {
					cachedCount++
				} else {
					ranCount++
				}
			} else if !p.Failed {
				noTestCount++
			}
		}
		if noTestCount > 0 {
			return fmt.Sprintf("go: %d/%d ok (%d cached, %d ran, %d no-tests)\n", okCount, total, cachedCount, ranCount, noTestCount)
		}
		return fmt.Sprintf("go: %d/%d ok (%d cached, %d ran)\n", okCount, total, cachedCount, ranCount)
	}
	if verbose {
		return renderAllGoEvents(stdout)
	}
	return renderFailureGoEvents(stdout)
}

func renderAllGoEvents(stdout string) string {
	var display strings.Builder
	for _, line := range splitLines(stdout) {
		event, ok := decodeGoEvent(line)
		if !ok {
			if strings.TrimSpace(line) == "" {
				continue
			}
			// An incomplete private-key header may have been inside the lost
			// event. Stop displaying at this boundary rather than echoing
			// malformed JSON or later body lines without their context.
			display.WriteString("[NOTE] Go event output withheld: incomplete or invalid event stream\n")
			break
		}
		display.WriteString(event.Output)
	}
	return display.String()
}

func renderFailureGoEvents(stdout string) string {
	type testState struct {
		passed  bool
		skipped bool
		failed  bool
	}
	type pkgSummary struct {
		done        bool
		passed      bool
		skipped     bool
		failed      bool
		cached      bool
		passedTests int
		tests       map[string]*testState
	}

	var events []goEvent
	malformed := false
	pkgs := make(map[string]*pkgSummary)

	ensurePkg := func(name string) *pkgSummary {
		p := pkgs[name]
		if p == nil {
			p = &pkgSummary{tests: make(map[string]*testState)}
			pkgs[name] = p
		}
		return p
	}

	for _, line := range splitLines(stdout) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		event, ok := decodeGoEvent(line)
		if !ok {
			malformed = true
			break
		}
		events = append(events, event)
		if event.Package == "" {
			continue
		}
		p := ensurePkg(event.Package)
		if event.Test != "" {
			ts := p.tests[event.Test]
			if ts == nil {
				ts = &testState{}
				p.tests[event.Test] = ts
			}
			switch event.Action {
			case "pass":
				ts.passed = true
				if strings.HasPrefix(event.Test, "Test") || strings.HasPrefix(event.Test, "Example") {
					p.passedTests++
				}
			case "skip":
				ts.skipped = true
			case "fail":
				ts.failed = true
			}
			continue
		}
		switch event.Action {
		case "output":
			if (strings.HasPrefix(event.Output, "ok ") || strings.HasPrefix(event.Output, "ok\t")) && strings.Contains(event.Output, "(cached)") {
				p.cached = true
			}
		case "pass":
			p.done, p.passed = true, true
		case "skip":
			p.done, p.skipped = true, true
		case "fail":
			p.done, p.failed = true, true
		}
	}

	if malformed {
		var display strings.Builder
		for _, event := range events {
			display.WriteString(event.Output)
		}
		display.WriteString("[NOTE] Go event output withheld: incomplete or invalid event stream\n")
		return display.String()
	}

	// Identify failing/unfinished packages and their bad tests + ancestors.
	keepPkg := make(map[string]bool, len(pkgs))
	badTestsByPkg := make(map[string][]string)
	failedCount, okCount, cachedCount, ranCount, noTestCount := 0, 0, 0, 0, 0

	for name, p := range pkgs {
		suppressible := p.done && !p.failed && (p.passed || p.skipped)
		if suppressible {
			if p.passed && p.passedTests > 0 {
				okCount++
				if p.cached {
					cachedCount++
				} else {
					ranCount++
				}
			} else {
				noTestCount++
			}
			continue
		}
		keepPkg[name] = true
		failedCount++
		for testName, ts := range p.tests {
			if ts.failed || (!ts.passed && !ts.skipped) {
				badTestsByPkg[name] = append(badTestsByPkg[name], testName)
			}
		}
	}

	isKeptTest := func(pkg, test string) bool {
		badList := badTestsByPkg[pkg]
		for _, bad := range badList {
			if test == bad || strings.HasPrefix(bad, test+"/") {
				return true
			}
		}
		return false
	}

	var display strings.Builder
	if failedCount > 0 {
		if noTestCount > 0 {
			fmt.Fprintf(&display, "go: %d failed, %d ok (%d cached, %d ran, %d no-tests)\n", failedCount, okCount, cachedCount, ranCount, noTestCount)
		} else {
			fmt.Fprintf(&display, "go: %d failed, %d ok (%d cached, %d ran)\n", failedCount, okCount, cachedCount, ranCount)
		}
	}

	var body strings.Builder
	for _, event := range events {
		if event.Output == "" {
			continue
		}
		if event.Package == "" || event.Action == "build-output" || event.Action == "build-fail" {
			body.WriteString(event.Output)
			continue
		}
		if !keepPkg[event.Package] {
			continue
		}
		if event.Test == "" || isKeptTest(event.Package, event.Test) {
			body.WriteString(event.Output)
		}
	}

	if body.Len() == 0 && len(events) > 0 {
		// Defensive fallback: never emit a blank failure output.
		for _, event := range events {
			if event.Output == "" {
				continue
			}
			if event.Test == "" || event.Action == "build-output" || event.Action == "build-fail" {
				body.WriteString(event.Output)
			}
		}
	}
	display.WriteString(body.String())
	return display.String()
}
