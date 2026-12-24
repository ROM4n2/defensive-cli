package reuse

import (
	"reflect"
	"strings"
	"testing"
)

func TestResumeEligibleMatrix(t *testing.T) {
	target := "tests/test_a.py"
	cases := []struct {
		name       string
		resume     bool
		acceptance bool
		target     *string
		engine     string
		label      string
		fast       bool
		want       bool
	}{
		{"resume-pytest-bare", true, false, nil, "pytest", "all", false, true},
		{"resume-go-bare", true, false, nil, "go", "all", false, true},
		{"resume-derived", true, false, nil, "pytest", "tests/test_a.py", false, true},
		{"disabled", false, false, nil, "pytest", "all", false, false},
		{"acceptance", true, true, nil, "pytest", "acceptance", false, false},
		{"target", true, false, &target, "pytest", "tests/test_a.py", false, false},
		{"node-engine", true, false, nil, "node", "all", false, false},
		{"fast-label", true, false, nil, "pytest", "fast", true, false},
		{"fast-not-configured", true, false, nil, "pytest", "fast", false, true},
	}
	for _, item := range cases {
		got := ResumeEligible(item.resume, item.acceptance, item.target, item.engine, item.label, item.fast)
		if got != item.want {
			t.Errorf("%s: ResumeEligible = %v want %v", item.name, got, item.want)
		}
	}
}

func TestSelectShardsMatchesTreeCommandAndOrder(t *testing.T) {
	shards := []string{"pkg/a", "pkg/b", "pkg/c"}
	progress := Progress{
		SchemaVersion: ProgressSchemaVersion,
		TreeHash:      "tree-1",
		Command:       []string{"go", "test", "./..."},
		Completed:     []string{"pkg/c", "pkg/a", "pkg/a", "stale"},
	}
	completed, pending, matched := SelectShards(progress, "tree-1", []string{"go", "test", "./..."}, shards)
	if !matched {
		t.Fatal("matching progress must be accepted")
	}
	if !reflect.DeepEqual(completed, []string{"pkg/a", "pkg/c"}) {
		t.Fatalf("completed = %v, want shard order", completed)
	}
	if !reflect.DeepEqual(pending, []string{"pkg/b"}) {
		t.Fatalf("pending = %v", pending)
	}

	invalid := []Progress{
		{SchemaVersion: "2", TreeHash: "tree-1", Command: []string{"go", "test", "./..."}, Completed: []string{"pkg/a"}},
		{SchemaVersion: ProgressSchemaVersion, TreeHash: "tree-2", Command: []string{"go", "test", "./..."}, Completed: []string{"pkg/a"}},
		{SchemaVersion: ProgressSchemaVersion, TreeHash: "tree-1", Command: []string{"go", "test", "."}, Completed: []string{"pkg/a"}},
	}
	for index, item := range invalid {
		done, todo, ok := SelectShards(item, "tree-1", []string{"go", "test", "./..."}, shards)
		if ok || len(done) != 0 || !reflect.DeepEqual(todo, shards) {
			t.Errorf("invalid[%d]: completed=%v pending=%v matched=%v", index, done, todo, ok)
		}
	}
}

func TestSelectResumeClassifiesTrustedLegacyAndPending(t *testing.T) {
	shards := []string{"pkg/a", "pkg/b", "pkg/c", "pkg/d"}
	progress := Progress{
		SchemaVersion: ProgressSchemaVersion,
		TreeHash:      "tree-1",
		Command:       []string{"go", "test", "./..."},
		Completed:     []string{"pkg/c", "pkg/a", "pkg/b", "stale"},
		Evidence:      map[string]int{"pkg/a": 2, "pkg/b": 0, "pkg/c": -1, "pkg/d": 1},
	}
	trusted, recheck, pending, matched := SelectResume(progress, "tree-1", []string{"go", "test", "./..."}, shards)
	if !matched {
		t.Fatal("matching progress must be accepted")
	}
	if !reflect.DeepEqual(trusted, []string{"pkg/a"}) ||
		!reflect.DeepEqual(recheck, []string{"pkg/b", "pkg/c"}) ||
		!reflect.DeepEqual(pending, []string{"pkg/d"}) {
		t.Fatalf("trusted=%v recheck=%v pending=%v", trusted, recheck, pending)
	}

	legacy := Progress{
		SchemaVersion: ProgressSchemaVersion,
		TreeHash:      "tree-1",
		Command:       []string{"go", "test", "./..."},
		Completed:     []string{"pkg/a"},
		Evidence:      map[string]int{"pkg/b": 5},
	}
	trusted, recheck, pending, matched = SelectResume(legacy, "tree-1", []string{"go", "test", "./..."}, shards)
	if !matched || len(trusted) != 0 || !reflect.DeepEqual(recheck, []string{"pkg/a"}) ||
		!reflect.DeepEqual(pending, []string{"pkg/b", "pkg/c", "pkg/d"}) {
		t.Fatalf("legacy trusted=%v recheck=%v pending=%v matched=%v", trusted, recheck, pending, matched)
	}

	for _, item := range []Progress{
		{SchemaVersion: "2", TreeHash: "tree-1", Command: []string{"go", "test", "./..."}, Completed: []string{"pkg/a"}, Evidence: map[string]int{"pkg/a": 1}},
		{SchemaVersion: ProgressSchemaVersion, TreeHash: "tree-2", Command: []string{"go", "test", "./..."}, Completed: []string{"pkg/a"}, Evidence: map[string]int{"pkg/a": 1}},
		{SchemaVersion: ProgressSchemaVersion, TreeHash: "tree-1", Command: []string{"go", "test", "."}, Completed: []string{"pkg/a"}, Evidence: map[string]int{"pkg/a": 1}},
	} {
		done, old, todo, ok := SelectResume(item, "tree-1", []string{"go", "test", "./..."}, shards)
		if ok || len(done) != 0 || len(old) != 0 || !reflect.DeepEqual(todo, shards) {
			t.Errorf("mismatched progress accepted: trusted=%v recheck=%v pending=%v matched=%v", done, old, todo, ok)
		}
	}
}

func TestLastPassTimestampValidation(t *testing.T) {
	valid := LastPass{Schema: 1, Tree: "tree", Fingerprint: "fp", VerifiedAt: "2026-12-21T01:02:03+00:00"}
	if timestamp, ok := LastPassTimestamp(valid, "tree", "fp"); !ok || timestamp != valid.VerifiedAt {
		t.Fatalf("valid timestamp rejected: %q %v", timestamp, ok)
	}
	zulu := valid
	zulu.VerifiedAt = "2026-12-21T01:02:03Z"
	if _, ok := LastPassTimestamp(zulu, "tree", "fp"); !ok {
		t.Fatal("zulu timestamp must be accepted")
	}
	bad := []LastPass{
		{Schema: 2, Tree: "tree", Fingerprint: "fp", VerifiedAt: valid.VerifiedAt},
		{Schema: 1, Tree: "other", Fingerprint: "fp", VerifiedAt: valid.VerifiedAt},
		{Schema: 1, Tree: "tree", Fingerprint: "other", VerifiedAt: valid.VerifiedAt},
		{Schema: 1, Tree: "tree", Fingerprint: "fp", VerifiedAt: ""},
		{Schema: 1, Tree: "tree", Fingerprint: "fp", VerifiedAt: strings.Repeat("a", 64)},
		{Schema: 1, Tree: "tree", Fingerprint: "fp", VerifiedAt: "not-a-time"},
		{Schema: 1, Tree: "tree", Fingerprint: "fp", VerifiedAt: "2026-12-21T01:02:03"},
	}
	for index, item := range bad {
		if timestamp, ok := LastPassTimestamp(item, "tree", "fp"); ok || timestamp != "" {
			t.Errorf("bad[%d]: accepted %q", index, timestamp)
		}
	}
}

func TestFullGoCommandAndFreshInvocations(t *testing.T) {
	full := [][]string{
		{"go", "test", "./..."},
		{"go", "test", "-count=1", "./..."},
	}
	for _, argv := range full {
		if !FullGoCommand(argv) {
			t.Errorf("FullGoCommand(%v) = false", argv)
		}
	}
	for _, argv := range [][]string{
		{"go", "test", "."},
		{"go", "test", "-run", "TestX", "./..."},
		{"go", "test", "-v", "./..."},
		{"go", "test", "./...", "./..."},
	} {
		if FullGoCommand(argv) {
			t.Errorf("FullGoCommand(%v) = true", argv)
		}
	}
	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"go", "test", "./..."}, []string{"go", "test", "-v", "-count=1", "./..."}},
		{[]string{"go", "test", "-count=1", "./..."}, []string{"go", "test", "-count=1", "-v", "./..."}},
		{[]string{"go", "-C", "desktop", "test", "./..."}, []string{"go", "-C", "desktop", "test", "-v", "-count=1", "./..."}},
	}
	for _, item := range cases {
		if got := FreshGoCommand(item.in); !reflect.DeepEqual(got, item.want) {
			t.Errorf("FreshGoCommand(%v) = %v want %v", item.in, got, item.want)
		}
	}
}

func TestGoReuseEligibility(t *testing.T) {
	argv := []string{"go", "test", "./..."}
	if !GoReuseEligible(true, false, "go", argv, true) {
		t.Fatal("full Go reuse should be eligible")
	}
	if GoReuseEligible(true, true, "go", argv, true) {
		t.Fatal("resume and full reuse must not stack")
	}
	if GoReuseEligible(false, false, "go", argv, true) {
		t.Fatal("reuse_full=false must not be eligible")
	}
	if GoReuseEligible(true, false, "pytest", argv, true) {
		t.Fatal("non-Go engine must not be eligible")
	}
	if GoReuseEligible(true, false, "go", []string{"go", "test", "-run", "X", "./..."}, true) {
		t.Fatal("selector command must not be eligible")
	}
	if GoReuseEligible(true, false, "go", argv, false) {
		t.Fatal("missing root go.mod must not be eligible")
	}
}

func TestPositiveGoPassAndCIEnv(t *testing.T) {
	for _, output := range []string{
		"--- PASS: TestExample (0.00s)\nok example.com/x 0.01s\n",
		"=== RUN   TestX\n--- PASS: TestX (0.00s)\n--- PASS: ExampleY (0.00s)\n",
		"prefix\n--- PASS: TestLine\n",
		"--- PASS: TestExample (0.00s)\r\n",
	} {
		if !PositiveGoPass(output) {
			t.Errorf("PositiveGoPass(%q) = false", output)
		}
	}
	for _, output := range []string{
		"ok  example.com/x [no tests to run]\n",
		"ok  example.com/x 0.01s\n",
		"--- FAIL: TestExample (0.00s)\n",
		"--- PASS: BenchmarkExample (0.00s)\n",
	} {
		if PositiveGoPass(output) {
			t.Errorf("PositiveGoPass(%q) = true", output)
		}
	}
	if DisabledByCI(nil) {
		t.Fatal("empty env must allow reuse")
	}
	if DisabledByCI([]string{"CI=", "PATH=x"}) {
		t.Fatal("empty CI value must allow reuse")
	}
	for _, key := range []string{"CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"} {
		if !DisabledByCI([]string{key + "=true"}) {
			t.Errorf("%s must disable reuse", key)
		}
	}
}

func TestFingerprintChangesWithInputs(t *testing.T) {
	candidates := []Candidate{{Argv: []string{"go", "test", "-v", "-count=1", "./..."}, Label: ""}}
	base := Fingerprint(candidates, []any{"go", "probe"}, []string{"B=2", "A=1"})
	reordered := Fingerprint(candidates, []any{"go", "probe"}, []string{"A=1", "B=2"})
	if base != reordered || len(base) != 64 {
		t.Fatalf("fingerprint must be stable across env order, len=%d", len(base))
	}
	changedEnv := Fingerprint(candidates, []any{"go", "probe"}, []string{"A=1", "B=3"})
	if changedEnv == base {
		t.Fatal("env change must change fingerprint")
	}
	changedTools := Fingerprint(candidates, []any{"go", "probe2"}, []string{"A=1", "B=2"})
	if changedTools == base {
		t.Fatal("tool probe change must change fingerprint")
	}
	changedInvocation := Fingerprint([]Candidate{{Argv: []string{"go", "test", "./..."}, Label: ""}}, []any{"go", "probe"}, []string{"A=1", "B=2"})
	if changedInvocation == base {
		t.Fatal("invocation change must change fingerprint")
	}
}
