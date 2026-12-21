package testplan

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestValidateTargetSuccessAndFailures(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(rel string) {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte("def test_ok():\n    assert True\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tests/test_api.py")

	label, err := ValidateTarget(root, "tests/test_api.py", "")
	if err != nil || label != "tests/test_api.py" {
		t.Fatalf("valid target: label=%q err=%v", label, err)
	}
	label, err = ValidateTarget(root, ".", root)
	if err != nil || label != "." {
		t.Fatalf("root target: label=%q err=%v", label, err)
	}
	label, err = ValidateTarget(root, "test_api.py", filepath.Join(root, "tests"))
	if err != nil || label != "tests/test_api.py" {
		t.Fatalf("base anchored target: label=%q err=%v", label, err)
	}

	cases := []struct {
		target string
		needle string
	}{
		{"", "invalid target ''"},
		{"-q", "invalid target '-q'"},
		{"tests; rm -rf /", "shell metacharacters are not allowed"},
		{"../outside", "outside the repository root"},
		{"missing_dir/file.py", "does not exist relative to"},
	}
	for _, item := range cases {
		_, targetErr := ValidateTarget(root, item.target, "")
		var typed *TargetError
		if !errors.As(targetErr, &typed) {
			t.Errorf("target %q: expected TargetError, got %v", item.target, targetErr)
			continue
		}
		if !strings.Contains(typed.Message, item.needle) {
			t.Errorf("target %q: message %q lacks %q", item.target, typed.Message, item.needle)
		}
		if typed.Hint != targetHint {
			t.Errorf("target %q: unexpected hint %q", item.target, typed.Hint)
		}
	}
}

func TestTargetBaseStaysInsideRoot(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "tests")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := TargetBase(root, root); got != root {
		t.Fatalf("TargetBase(%q) = %q, want %q", root, got, root)
	}
	if got := TargetBase(inside, root); got != inside {
		t.Fatalf("inside base = %q, want %q", got, inside)
	}
	outside := t.TempDir()
	if got := TargetBase(outside, root); got != root {
		t.Fatalf("outside base should fall back to root, got %q", got)
	}
	if got := TargetBase("", root); got != root {
		t.Fatalf("empty base should be root, got %q", got)
	}
}

func TestChangedTestsFiltersSortsDedupesAndCaps(t *testing.T) {
	existing := map[string]bool{
		"tests/test_z.py": true, "tests/test_a.py": true, "tests/test_b.py": true,
		"tests/test_c.py": true, "tests/test_d.py": true, "tests/test_e.py": true,
		"tests/test_f.py": true, "tests/helper.py": true, "tests/test_deleted.py": false,
	}
	entries := []Change{
		{Code: " M", Rel: "README.md"},
		{Code: "??", Rel: "tests/test_z.py"},
		{Code: "??", Rel: "tests/test_z.py"},
		{Code: " M", Rel: "tests/test_b.py"},
		{Code: "??", Rel: "tests/test_a.py"},
		{Code: "??", Rel: "tests/test_c.py"},
		{Code: "??", Rel: "tests/test_d.py"},
		{Code: "??", Rel: "tests/test_e.py"},
		{Code: "??", Rel: "tests/test_f.py"},
		{Code: "??", Rel: "tests/helper.py"},
		{Code: " D", Rel: "tests/test_deleted.py"},
		{Code: "??", Rel: "folder/test_root.py"},
		{Code: "??", Rel: "notes_test.py"},
		{Code: "??", Rel: "notes.txt"},
	}
	isFile := func(rel string) bool { return existing[rel] }
	got := ChangedTests(entries, "pytest", isFile)
	want := []string{"tests/helper.py", "tests/test_a.py", "tests/test_b.py", "tests/test_c.py", "tests/test_d.py"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangedTests = %v, want %v", got, want)
	}
	if got := ChangedTests(entries, "go", isFile); got != nil {
		t.Fatalf("non-pytest engine must not derive tests: %v", got)
	}
}

func TestPlansAndPyRepr(t *testing.T) {
	command := []string{"pytest", "-q"}
	bare := BarePlan(command, nil)
	if bare.Label != "all" || bare.RecordReceipt != true || !reflect.DeepEqual(bare.Argv, command) {
		t.Fatalf("bare all plan = %+v", bare)
	}
	bare = BarePlan(command, []string{"tests/a.py", "tests/b.py"})
	if bare.Label != "tests/a.py tests/b.py" || len(bare.Argv) != 4 || bare.Argv[2] != "tests/a.py" {
		t.Fatalf("derived plan = %+v", bare)
	}
	targeted := TargetPlan(command, "tests/a.py")
	if targeted.Label != "tests/a.py" || targeted.RecordReceipt || targeted.Argv[2] != "tests/a.py" {
		t.Fatalf("targeted plan = %+v", targeted)
	}
	if got := pyRepr("a'b"); got != `"a'b"` {
		t.Fatalf("pyRepr mixed quotes = %q", got)
	}
	if got := pyRepr(`a\b`); got != `'a\\b'` {
		t.Fatalf("pyRepr backslash = %q", got)
	}
}
