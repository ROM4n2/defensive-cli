package engine

import (
	"bytes"
	"encoding/xml"
	"path"
	"path/filepath"
	"strings"
)

// PythonFileEvidence summarizes positive/failure/skip evidence for one pytest
// file or classname extracted from JUnit XML (#104).
type PythonFileEvidence struct {
	Key     string
	Passed  int
	Failed  int
	Skipped int
	OK      bool
}

// PythonJUnitEvidence is the normalized result parsed from pytest --junitxml.
type PythonJUnitEvidence struct {
	Success      bool
	TotalPassed  int
	TotalFailed  int
	TotalSkipped int
	Files        map[string]PythonFileEvidence
	Classes      map[string]PythonFileEvidence
}

type junitTestSuites struct {
	XMLName xml.Name         `xml:"testsuites"`
	Suites  []junitTestSuite `xml:"testsuite"`
}

type junitTestSuite struct {
	XMLName   xml.Name        `xml:"testsuite"`
	File      string          `xml:"file,attr"`
	Tests     int             `xml:"tests,attr"`
	Failures  int             `xml:"failures,attr"`
	Errors    int             `xml:"errors,attr"`
	Skipped   int             `xml:"skipped,attr"`
	TestCases []junitTestCase `xml:"testcase"`
}

type junitTestCase struct {
	ClassName string          `xml:"classname,attr"`
	Name      string          `xml:"name,attr"`
	File      string          `xml:"file,attr"`
	Failure   *junitMessage   `xml:"failure"`
	Error     *junitMessage   `xml:"error"`
	Skipped   *junitMessage   `xml:"skipped"`
}

type junitMessage struct {
	Message string `xml:"message,attr"`
}

// ParsePytestJUnitXML parses pytest's built-in --junitxml report using Go
// stdlib encoding/xml (#104). It fails closed on malformed, empty, or unknown
// XML payloads and zero-testcase suites.
func ParsePytestJUnitXML(raw []byte) (PythonJUnitEvidence, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return PythonJUnitEvidence{}, false
	}
	var rootProbe struct {
		XMLName xml.Name
	}
	if err := xml.Unmarshal(trimmed, &rootProbe); err != nil {
		return PythonJUnitEvidence{}, false
	}
	var suites []junitTestSuite
	switch rootProbe.XMLName.Local {
	case "testsuite":
		var single junitTestSuite
		if err := xml.Unmarshal(trimmed, &single); err != nil {
			return PythonJUnitEvidence{}, false
		}
		suites = []junitTestSuite{single}
	case "testsuites":
		var multi junitTestSuites
		if err := xml.Unmarshal(trimmed, &multi); err != nil {
			return PythonJUnitEvidence{}, false
		}
		suites = multi.Suites
	default:
		return PythonJUnitEvidence{}, false
	}
	if len(suites) == 0 {
		return PythonJUnitEvidence{}, false
	}

	ev := PythonJUnitEvidence{
		Success: true,
		Files:   make(map[string]PythonFileEvidence),
		Classes: make(map[string]PythonFileEvidence),
	}
	totalCases := 0
	for _, suite := range suites {
		if suite.Failures > 0 || suite.Errors > 0 {
			ev.Success = false
		}
		suiteFile := strings.ReplaceAll(strings.TrimSpace(suite.File), "\\", "/")
		for _, tc := range suite.TestCases {
			totalCases++
			className := strings.TrimSpace(tc.ClassName)
			fileName := strings.ReplaceAll(strings.TrimSpace(tc.File), "\\", "/")
			if fileName == "" {
				fileName = suiteFile
			}
			if className == "" && fileName == "" {
				return PythonJUnitEvidence{}, false
			}
			failed := tc.Failure != nil || tc.Error != nil
			skipped := !failed && tc.Skipped != nil
			passed := !failed && !skipped
			if failed {
				ev.TotalFailed++
				ev.Success = false
			} else if skipped {
				ev.TotalSkipped++
			} else {
				ev.TotalPassed++
			}
			if fileName != "" {
				addPyEvidence(ev.Files, fileName, passed, failed, skipped)
			}
			if className != "" {
				addPyEvidence(ev.Classes, className, passed, failed, skipped)
			}
		}
	}
	if totalCases == 0 {
		return PythonJUnitEvidence{}, false
	}
	return ev, true
}

func addPyEvidence(target map[string]PythonFileEvidence, key string, passed, failed, skipped bool) {
	cur, exists := target[key]
	if !exists {
		cur = PythonFileEvidence{Key: key, OK: true}
	}
	if passed {
		cur.Passed++
	}
	if failed {
		cur.Failed++
		cur.OK = false
	}
	if skipped {
		cur.Skipped++
	}
	target[key] = cur
}

// PythonCommandAllowlisted verifies argv is a strict canonical full-suite
// pytest invocation without partial selection, plugin overrides, or custom
// report flags.
func PythonCommandAllowlisted(argv []string) (bool, string) {
	if len(argv) == 0 {
		return false, "empty test command"
	}
	head := strings.ToLower(path.Base(filepath.ToSlash(argv[0])))
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		head = strings.TrimSuffix(head, ext)
	}
	var args []string
	switch {
	case head == "pytest" || head == "py.test":
		args = argv[1:]
	case strings.HasPrefix(head, "python"):
		if len(argv) < 3 || argv[1] != "-m" || (argv[2] != "pytest" && argv[2] != "py.test") {
			return false, "only canonical `python -m pytest` commands are eligible for impact selection or caching"
		}
		args = argv[3:]
	default:
		return false, "command is not a canonical pytest full-suite entry"
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-q", arg == "-qq", arg == "-v", arg == "-vv", arg == "-ra",
			arg == "-rA", arg == "--no-header", arg == "--no-summary":
			continue
		case strings.HasPrefix(arg, "--tb="),
			strings.HasPrefix(arg, "--color="),
			strings.HasPrefix(arg, "--verbosity="):
			continue
		case arg == "--tb":
			if i+1 >= len(args) || !validPytestTB(args[i+1]) {
				return false, "invalid or incomplete pytest --tb flag"
			}
			i++
			continue
		case arg == "--color":
			if i+1 >= len(args) || !validPytestColor(args[i+1]) {
				return false, "invalid or incomplete pytest --color flag"
			}
			i++
			continue
		default:
			return false, "non-canonical pytest argument disables impact selection and caching: " + arg
		}
	}
	return true, ""
}

func validPytestTB(val string) bool {
	switch val {
	case "auto", "long", "short", "line", "native", "no":
		return true
	default:
		return false
	}
}

func validPytestColor(val string) bool {
	switch val {
	case "yes", "no", "auto":
		return true
	default:
		return false
	}
}
