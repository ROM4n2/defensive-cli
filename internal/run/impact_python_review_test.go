package run

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func TestCollectPythonUnitBlobsFollowsConftestTransitiveImports(t *testing.T) {
	runTestParallel(t)
	sources := map[string][]byte{
		"src/app/__init__.py":        []byte(""),
		"src/app/fixtures_helper.py": []byte("VAL = 1\n"),
		"tests/sub/conftest.py":      []byte("from app.fixtures_helper import VAL\n"),
		"tests/sub/test_math.py":     []byte("def test_ok(): assert True\n"),
	}
	snap, reason, ok := testplan.BuildPythonGraphSnapshot(sources)
	if !ok {
		t.Fatalf("snapshot failed: %s", reason)
	}
	blobs := map[string]string{
		"src/app/__init__.py":        "h-init",
		"src/app/fixtures_helper.py": "h-helper-1",
		"tests/sub/conftest.py":      "h-conf",
		"tests/sub/test_math.py":     "h-test",
	}
	got := collectPythonUnitBlobs("tests/sub/test_math.py", snap, blobs)
	for _, want := range []string{"tests/sub/test_math.py", "tests/sub/conftest.py", "src/app/__init__.py", "src/app/fixtures_helper.py"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("missing transitive conftest dependency %q in unit blobs: %v", want, got)
		}
	}
}

func TestReadPythonSourcesDoesNotIgnoreAppEnvPackage(t *testing.T) {
	runTestParallel(t)
	root := t.TempDir()
	rel := "src/app/env/settings.py"
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("DEBUG = False\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sources, reason, ok := readPythonSources(root, map[string]string{rel: "blob-1"})
	if !ok || reason != "" {
		t.Fatalf("readPythonSources failed: ok=%v reason=%q", ok, reason)
	}
	if _, exists := sources[rel]; !exists {
		t.Fatalf("expected tracked %s to be included, got %v", rel, sources)
	}
}

func TestFailedPythonUnitsFromReportIncludesMissingAndSkippedFiles(t *testing.T) {
	runTestParallel(t)
	dir := t.TempDir()
	reportPath := filepath.Join(dir, "junit.xml")
	xml := `<?xml version="1.0" encoding="utf-8"?>
<testsuite name="pytest" errors="0" failures="1" skipped="1" tests="3">
  <testcase classname="tests.test_a" name="test_fail" file="tests/test_a.py"><failure message="boom" /></testcase>
  <testcase classname="tests.test_b" name="test_skip" file="tests/test_b.py"><skipped /></testcase>
  <testcase classname="tests.test_d" name="test_pass" file="tests/test_d.py" />
</testsuite>`
	if err := os.WriteFile(reportPath, []byte(xml), 0o644); err != nil {
		t.Fatal(err)
	}
	got := failedPythonUnitsFromReport(dir, reportPath, []string{"tests/test_a.py", "tests/test_b.py", "tests/test_c.py", "tests/test_d.py"})
	want := []string{"tests/test_a.py", "tests/test_b.py", "tests/test_c.py"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("failedPythonUnitsFromReport = %v, want %v", got, want)
	}
}
