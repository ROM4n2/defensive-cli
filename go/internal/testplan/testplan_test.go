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

func writeTestFile(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func seedGoRepo(t *testing.T, root string, withNested bool) {
	t.Helper()
	writeTestFile(t, root, "go.mod", "module example.com/demo\n\ngo 1.22\n")
	writeTestFile(t, root, "main_test.go", "package demo\n")
	writeTestFile(t, root, "internal/memory/store_test.go", "package memory\n")
	if withNested {
		writeTestFile(t, root, "desktop/go.mod", "module example.com/demo/desktop\n\ngo 1.22\n")
		writeTestFile(t, root, "desktop/bridge/bridge_test.go", "package bridge\n")
	}
}

func TestGoPlanTargetNormalizesAndResolvesModule(t *testing.T) {
	cases := []struct {
		rawTarget string
		wantLabel string
		wantArg   string
	}{
		{"internal/memory", "./internal/memory", "./internal/memory"},
		{"./internal/memory", "./internal/memory", "./internal/memory"},
		{`.\internal\memory\\`, "./internal/memory", "./internal/memory"},
		{"internal/memory/...", "./internal/memory/...", "./internal/memory/..."},
		{"./internal/memory/...", "./internal/memory/...", "./internal/memory/..."},
		{`.\internal\memory\...`, "./internal/memory/...", "./internal/memory/..."},
		{".", ".", "."},
		{"./", ".", "."},
		{`.\`, ".", "."},
		{"./...", "./...", "./..."},
		{"...", "./...", "./..."},
		{`.\...`, "./...", "./..."},
		{"internal/memory/store_test.go", "./internal/memory", "./internal/memory"},
		{`.\internal\memory\store_test.go`, "./internal/memory", "./internal/memory"},
		{"main_test.go", ".", "."},
		{"desktop/bridge", "./desktop/bridge", "./bridge"},
		{"desktop/...", "./desktop/...", "./..."},
	}
	for _, item := range cases {
		root := t.TempDir()
		seedGoRepo(t, root, true)
		got, err := GoPlanTarget(root, item.rawTarget, "")
		if err != nil {
			t.Fatalf("GoPlanTarget(%q): %v", item.rawTarget, err)
		}
		if got.Label != item.wantLabel || got.ModuleArg != item.wantArg {
			t.Fatalf("GoPlanTarget(%q) = %+v, want label %q arg %q", item.rawTarget, got, item.wantLabel, item.wantArg)
		}
	}
	root := t.TempDir()
	seedGoRepo(t, root, true)
	got, err := GoPlanTarget(root, "./bridge", filepath.Join(root, "desktop"))
	if err != nil {
		t.Fatalf("base-anchored target: %v", err)
	}
	if got.Label != "./desktop/bridge" || got.ModuleArg != "./bridge" || got.ModuleDir != filepath.Join(root, "desktop") {
		t.Fatalf("base target = %+v", got)
	}
}

func TestGoPlanTargetRejectsInvalidTargets(t *testing.T) {
	root := t.TempDir()
	seedGoRepo(t, root, true)
	cases := []string{
		"", "-q", "..", "../outside", "../outside/...", "internal/../../outside",
		"internal/memory/../../../...", "/...", "/", "main_test.go/...", "missing/pkg", "missing/pkg/...",
		"tests; rm -rf /", "--capture=no",
	}
	for _, target := range cases {
		_, err := GoPlanTarget(root, target, "")
		var typed *TargetError
		if !errors.As(err, &typed) {
			t.Errorf("GoPlanTarget(%q): expected TargetError, got %v", target, err)
		}
	}
}

func TestGoTestArgvAndWithGoDir(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/demo\n")
	if got := WithGoDir([]string{"go", "test", "./..."}, root, root); !reflect.DeepEqual(got, []string{"go", "test", "./..."}) {
		t.Fatalf("root module argv changed: %v", got)
	}
	nested := filepath.Join(root, "desktop")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	got := WithGoDir([]string{"go", "test", "./..."}, nested, root)
	want := []string{"go", "-C", "desktop", "test", "./..."}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("nested argv = %v, want %v", got, want)
	}
	cases := []struct {
		command []string
		target  string
		want    []string
	}{
		{[]string{"go", "test", "./..."}, "./internal/memory", []string{"go", "test", "./internal/memory"}},
		{[]string{"go", "test", "-race", "-count=1", "./..."}, "./internal/memory", []string{"go", "test", "-race", "-count=1", "./internal/memory"}},
		{[]string{"go", "test", "-v", "./...", "-run", "TestStore"}, "./internal/memory", []string{"go", "test", "-v", "./internal/memory", "-run", "TestStore"}},
		{[]string{"go", "test", "-race"}, "./internal/memory", []string{"go", "test", "-race", "./internal/memory"}},
	}
	for _, item := range cases {
		if got := GoTestArgv(item.command, item.target); !reflect.DeepEqual(got, item.want) {
			t.Errorf("GoTestArgv(%v, %q) = %v, want %v", item.command, item.target, got, item.want)
		}
	}
}

func TestGoModuleDirsDiscoversRootAndNestedOnly(t *testing.T) {
	root := t.TempDir()
	seedGoRepo(t, root, true)
	for _, rel := range []string{"vendor/x", "testdata/fixture", "node_modules/pkg", "desktop/vendor/y", ".hidden/z", "venv", "__pycache__"} {
		writeTestFile(t, root, rel+"/go.mod", "module example.com/ignored\n")
	}
	dirs := GoModuleDirs(root)
	got := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, filepath.ToSlash(rel))
	}
	if !reflect.DeepEqual(got, []string{".", "desktop"}) {
		t.Fatalf("module dirs = %v", got)
	}
	if dirs := GoModuleDirs(t.TempDir()); len(dirs) != 0 {
		t.Fatalf("rootless repo must have no Go modules, got %v", dirs)
	}
}

func TestFlatPytestEntryAdmission(t *testing.T) {
	okScope := func([]string) bool { return true }
	root := t.TempDir()
	writeTestFile(t, root, "calc.py", "def square(n):\n    return n * n\n")
	writeTestFile(t, root, "test_calc.py", "def test_square():\n    assert True\n")
	entry := FlatPytestEntry(root, "", okScope)
	if !entry.Found || entry.Reason != "" || entry.SuggestDiscovery {
		t.Fatalf("flat entry = %+v", entry)
	}
	if entry.NextAction() != "run `dfs-cli run` to verify the whole pytest suite." {
		t.Fatalf("found next action = %q", entry.NextAction())
	}

	empty := t.TempDir()
	entry = FlatPytestEntry(empty, "", okScope)
	if entry.Found || entry.SuggestDiscovery {
		t.Fatalf("empty entry = %+v", entry)
	}
	if !strings.Contains(entry.Reason, "no root test manifest") || strings.Contains(entry.NextAction(), "--discover") {
		t.Fatalf("empty reason/action = %q / %q", entry.Reason, entry.NextAction())
	}

	mixed := t.TempDir()
	writeTestFile(t, mixed, "test_calc.py", "def test_square():\n    assert True\n")
	if err := os.MkdirAll(filepath.Join(mixed, "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	entry = FlatPytestEntry(mixed, "", okScope)
	if entry.Found || !entry.SuggestDiscovery || !strings.Contains(entry.NextAction(), "--discover") {
		t.Fatalf("mixed entry = %+v", entry)
	}

	rootGo := t.TempDir()
	writeTestFile(t, rootGo, "main.go", "package main\n")
	entry = FlatPytestEntry(rootGo, "", okScope)
	if entry.Found || entry.SuggestDiscovery || !strings.Contains(entry.Reason, "unrecognized root files") {
		t.Fatalf("root-go entry = %+v", entry)
	}

	ignored := t.TempDir()
	writeTestFile(t, ignored, "test_calc.py", "def test_square():\n    assert True\n")
	entry = FlatPytestEntry(ignored, "", func([]string) bool { return false })
	if entry.Found || !strings.Contains(entry.Reason, "ignored Python files") {
		t.Fatalf("ignored entry = %+v", entry)
	}

	noTests := t.TempDir()
	writeTestFile(t, noTests, "calc.py", "VALUE = 1\n")
	entry = FlatPytestEntry(noTests, "", okScope)
	if entry.Found || entry.Reason == "" {
		t.Fatalf("no-test entry = %+v", entry)
	}

	addopts := FlatPytestEntry(ignored, "-k negative", okScope)
	if addopts.Found || !strings.Contains(addopts.Reason, "PYTEST_ADDOPTS") {
		t.Fatalf("addopts entry = %+v", addopts)
	}
}

func TestFlatPytestCommandAppendsFlatFlags(t *testing.T) {
	got := FlatPytestCommand([]string{"pytest", "-q"})
	want := []string{
		"pytest", "-q", "-o", "addopts=", "-o", "testpaths=", "-o", "norecursedirs=*",
		"--confcutdir=.", "-p", "no:cacheprovider",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("flat command = %v, want %v", got, want)
	}
}

func TestBuildPlanVariants(t *testing.T) {
	root := t.TempDir()
	seedGoRepo(t, root, true)
	writeTestFile(t, root, "tests/test_a.py", "")
	writeTestFile(t, root, "tests/test_b.py", "")
	exists := func(rel string) bool {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		return err == nil && info.Mode().IsRegular()
	}

	target := "tests/test_a.py"
	plan, err := BuildPlan(BuildRequest{
		Root: root, TestCommand: []string{"pytest", "-q"}, EngineName: "pytest",
		Target: &target, FileExists: exists,
	})
	if err != nil || plan.Label != "tests/test_a.py" || plan.RecordReceipt ||
		!reflect.DeepEqual(plan.Argv, []string{"pytest", "-q", "tests/test_a.py"}) {
		t.Fatalf("pytest target plan = %+v err=%v", plan, err)
	}

	goTarget := "internal/memory"
	plan, err = BuildPlan(BuildRequest{
		Root: root, TestCommand: []string{"go", "test", "./..."}, EngineName: "go",
		Target: &goTarget, FileExists: exists,
	})
	if err != nil || plan.Label != "./internal/memory" || plan.RecordReceipt ||
		!reflect.DeepEqual(plan.Argv, []string{"go", "test", "./internal/memory"}) {
		t.Fatalf("go target plan = %+v err=%v", plan, err)
	}
	goFull := "..."
	plan, err = BuildPlan(BuildRequest{
		Root: root, TestCommand: []string{"go", "test", "./..."}, EngineName: "go",
		Target: &goFull, FileExists: exists,
	})
	if err != nil || plan.Label != "./..." || !plan.RecordReceipt {
		t.Fatalf("go full wildcard plan = %+v err=%v", plan, err)
	}

	plan, err = BuildPlan(BuildRequest{
		Root: root, TestCommand: []string{"pytest", "-q"}, FastCommand: []string{"pytest", "-q", "tests/test_a.py"},
		EngineName: "pytest", FileExists: exists,
	})
	if err != nil || plan.Label != "fast" || !plan.RecordReceipt ||
		!reflect.DeepEqual(plan.Argv, []string{"pytest", "-q", "tests/test_a.py"}) {
		t.Fatalf("fast plan = %+v err=%v", plan, err)
	}

	changes := []Change{
		{Code: "??", Rel: "tests/test_b.py"}, {Code: "??", Rel: "tests/test_a.py"},
	}
	plan, err = BuildPlan(BuildRequest{
		Root: root, TestCommand: []string{"pytest", "-q"}, EngineName: "pytest",
		Changed: changes, FileExists: exists,
	})
	if err != nil || plan.Label != "tests/test_a.py tests/test_b.py" || len(plan.Argv) != 4 || !plan.RecordReceipt {
		t.Fatalf("derived plan = %+v err=%v", plan, err)
	}

	flat := FlatPytestCommand([]string{"pytest", "-q"})
	plan, err = BuildPlan(BuildRequest{
		Root: root, TestCommand: []string{"pytest", "-q"}, EngineName: "pytest",
		Changed: changes, FileExists: exists, FlatCommand: flat,
	})
	if err != nil || plan.Label != "all" || !reflect.DeepEqual(plan.Argv, flat) || !plan.RecordReceipt {
		t.Fatalf("flat plan = %+v err=%v", plan, err)
	}
}

func TestDiscoverFindsEligibleNestedManifestsSorted(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "server/go.mod", "module example.com/server\n")
	writeTestFile(t, root, "web/package.json", "{}\n")
	writeTestFile(t, root, "api/pyproject.toml", "[project]\n")
	for _, rel := range []string{"fixtures/sample", "testdata/example", "node_modules/dep", "vendor/dep", ".hidden"} {
		writeTestFile(t, root, rel+"/package.json", "{}\n")
	}
	candidates, err := Discover(root)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	got := make([]string, 0, len(candidates))
	for _, item := range candidates {
		got = append(got, item.Path+" ("+item.Engine+")")
	}
	want := []string{"api (python)", "server (go)", "web (node)"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
}

func TestDiscoverRejectsIncompleteDepth(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "server/go.mod", "module example.com/server\n")
	deep := root
	for index := 0; index < 7; index++ {
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Discover(root)
	if err == nil || !strings.Contains(err.Error(), "exceeded depth 6") {
		t.Fatalf("expected depth error, got %v", err)
	}
}

func TestIsScopedGoEntry(t *testing.T) {
	root := t.TempDir()
	seedGoRepo(t, root, true)
	module := filepath.Join(root, "desktop")
	if !IsScopedGoEntry(root, "./desktop/...", module) {
		t.Fatal("nested go module wildcard target should be scoped")
	}
	if IsScopedGoEntry(root, "./...", root) {
		t.Fatal("root module target is not a scoped rootless entry")
	}
}
