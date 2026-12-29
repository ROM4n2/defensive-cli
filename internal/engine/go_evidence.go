package engine

import (
	"encoding/json"
	"fmt"
	"strings"
)

// goTestIndex recognizes the native Go test command, including the global -C flag.
// Other Go subcommands remain opaque configured checks.
func goTestIndex(argv []string) int {
	if For(argv) != "go" || len(argv) < 2 {
		return -1
	}
	index := 1
	if argv[index] == "-C" {
		index += 2
	} else if strings.HasPrefix(argv[index], "-C=") {
		index++
	}
	if index < len(argv) && argv[index] == "test" {
		return index
	}
	return -1
}

func IsGoTest(argv []string) bool { return goTestIndex(argv) >= 0 }

// TestCommand requests native Go test events without changing the selected tests,
// build flags or arguments to the test binary. A conflicting reporter flag or
// missing event stream is rejected by evidence validation, never treated as pass.
func TestCommand(argv []string) []string {
	index := goTestIndex(argv)
	if index < 0 {
		return argv
	}
	for _, arg := range argv[index+1:] {
		if arg == "-args" || arg == "--" {
			break
		}
		if arg == "-json" || arg == "-json=true" {
			return argv
		}
	}
	out := append([]string(nil), argv[:index+1]...)
	out = append(out, "-json")
	return append(out, argv[index+1:]...)
}

// UncachedGoTestCommand adds -count=1 only if neither the configured command
// nor the effective GOFLAGS already specifies a test repeat count. Explicit
// counts (including -test.count) and all other flags are left in place.
func UncachedGoTestCommand(argv []string, goflags string) []string {
	index := goTestIndex(argv)
	if index < 0 {
		return argv
	}
	for _, arg := range argv[index+1:] {
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if name == "count" || name == "test.count" {
			return argv
		}
	}
	// Be conservative about quoted GOFLAGS and count-like arguments: Go owns
	// their syntax. If a count could already be supplied, preserve it and
	// let native package evidence reject a cached outcome.
	if strings.Contains(goflags, "-count") || strings.Contains(goflags, "-test.count") {
		return argv
	}
	out := append([]string(nil), argv[:index+1]...)
	out = append(out, "-count=1")
	return append(out, argv[index+1:]...)
}

type goEvent struct {
	Action     string
	Package    string
	ImportPath string
	Test       string
	Output     string
}

func decodeGoEvent(line string) (goEvent, bool) {
	var event goEvent
	err := json.Unmarshal([]byte(line), &event)
	return event, err == nil && event.Action != "" && (event.Package != "" || event.ImportPath != "")
}

// GoEventInfo exposes decoded lifecycle fields from a single native go test -json event.
type GoEventInfo struct {
	Action     string
	Package    string
	ImportPath string
	Test       string
	Output     string
}

// GoEventLifecycle extracts Action, Package, Test, and Output from a valid native
// JSON event. Malformed events return ok=false.
func GoEventLifecycle(line string) (GoEventInfo, bool) {
	event, ok := decodeGoEvent(line)
	if !ok {
		return GoEventInfo{}, false
	}
	return GoEventInfo{
		Action:     event.Action,
		Package:    event.Package,
		ImportPath: event.ImportPath,
		Test:       event.Test,
		Output:     event.Output,
	}, true
}

// GoEventOutput extracts only decoded native event output for presentation;
// valid metadata-only events return an empty string. Never echo malformed JSON.
func GoEventOutput(line string) (string, bool) {
	event, ok := decodeGoEvent(line)
	return event.Output, ok
}

const NoCompleteGoEvidenceReason = "no complete native go test event stream"

type GoEvidence struct {
	Passed int
	Valid  bool
}

// GoPackageEvidence summarizes native go test -json events for one package.
type GoPackageEvidence struct {
	Passed int
	OK     bool
	Failed bool
	Cached bool
}

func parseGoPackageEvents(stdout string) (map[string]GoPackageEvidence, bool) {
	type pkgState struct {
		running map[string]bool
		passed  int
		done    bool
		ok      bool
		failed  bool
		cached  bool
	}
	packages := map[string]*pkgState{}
	for _, line := range splitLines(stdout) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		event, ok := decodeGoEvent(line)
		if !ok {
			return nil, false
		}
		if event.Package == "" {
			// Go emits build-output/build-fail events with an ImportPath.
			if event.Action != "build-output" {
				return nil, false
			}
			continue
		}
		p := packages[event.Package]
		if p == nil {
			p = &pkgState{running: map[string]bool{}}
			packages[event.Package] = p
		}
		if event.Test != "" {
			switch event.Action {
			case "run":
				p.running[event.Test] = true
			case "pass":
				if p.running[event.Test] && (strings.HasPrefix(event.Test, "Test") || strings.HasPrefix(event.Test, "Example")) {
					p.passed++
				}
				delete(p.running, event.Test)
			case "skip", "fail":
				delete(p.running, event.Test)
			}
		} else {
			switch event.Action {
			case "output":
				if (strings.HasPrefix(event.Output, "ok ") || strings.HasPrefix(event.Output, "ok\t")) && strings.Contains(event.Output, "(cached)") {
					p.cached = true
				}
			case "pass":
				p.done, p.ok = true, true
			case "skip":
				p.done, p.ok = true, false
			case "fail":
				p.done, p.ok, p.failed = true, false, true
			}
		}
	}
	if len(packages) == 0 {
		return nil, false
	}
	result := make(map[string]GoPackageEvidence, len(packages))
	for name, p := range packages {
		if !p.done || len(p.running) > 0 {
			return nil, false
		}
		result[name] = GoPackageEvidence{
			Passed: p.passed,
			OK:     p.ok,
			Failed: p.failed,
			Cached: p.cached,
		}
	}
	return result, true
}

// NativeGoPackageEvidence reports per-package pass, zero-test, cached and fail
// outcomes from a complete native go test -json event stream.
func NativeGoPackageEvidence(stdout string) (map[string]GoPackageEvidence, bool) {
	return parseGoPackageEvents(stdout)
}

// NativeGoEvidence counts completed Test/Example pass events in packages that
// themselves passed. Package-level "ok", skips, benchmarks and arbitrary Output
// strings are not test evidence. Cached native successes replay their native
// events; their package output still reports "(cached)".
func NativeGoEvidence(stdout string) GoEvidence {
	packages, ok := parseGoPackageEvents(stdout)
	if !ok {
		return GoEvidence{}
	}
	passed := 0
	for _, p := range packages {
		if p.Failed {
			return GoEvidence{}
		}
		if p.OK {
			passed += p.Passed
		}
	}
	return GoEvidence{Passed: passed, Valid: true}
}

// GoDisplayOutput reconstructs useful native text without streaming JSON or
// counting test events from rendered/logged strings. Successful nonverbose runs
// return a single compact O(1) summary line instead of per-package output spam.
func GoDisplayOutput(argv []string, stdout string, success bool) string {
	verbose := !success
	for _, arg := range argv[goTestIndex(argv)+1:] {
		if arg == "-args" || arg == "--" {
			break
		}
		if arg == "-v" || arg == "-v=true" || arg == "-test.v" || arg == "-test.v=true" {
			verbose = true
		}
	}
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
		if verbose || event.Test == "" && (strings.HasPrefix(event.Output, "ok ") || strings.HasPrefix(event.Output, "ok\t") || strings.HasPrefix(event.Output, "? ") || strings.HasPrefix(event.Output, "?\t") || event.Action == "build-output") {
			display.WriteString(event.Output)
		}
	}
	return display.String()
}
