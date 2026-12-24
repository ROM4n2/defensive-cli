package engine

import "testing"

func TestNativeNodeEvidence(t *testing.T) {
	for _, tc := range []struct {
		output string
		pass   int
	}{
		{"ℹ tests 0\nℹ pass 0\n", 0},
		{"# tests 1\n# pass 0\n# skipped 1\n", 0},
		{"ℹ tests 2\nℹ pass 1\nℹ skipped 1\n", 1},
		{"# tests 3\n# pass 3\n", 3},
		{"# pass 3\n", 0},
		{"# tests 2\n# pass 3\n", 0},
		{"random text", 0},
	} {
		if got := NodePositiveEvidence(tc.output); got != tc.pass {
			t.Fatalf("%q => %d want %d", tc.output, got, tc.pass)
		}
	}
}
func TestExplicitNodeWrapperZeros(t *testing.T) {
	for _, out := range []string{"ℹ tests 0\nℹ pass 0\n", "# tests 1\n# pass 0\n# skipped 1", "Tests: 1 skipped, 1 total", "      Tests  no tests", "Tests  0 passed | 1 skipped (1)", "No tests found, exiting with code 0", "No test files found, exiting with code 0", "  0 passing (2ms)"} {
		if EmptyRunReason("node", out) == "" {
			t.Fatalf("zero wrapper summary accepted: %q", out)
		}
	}
	if EmptyRunReason("node", "Tests: 1 passed, 1 total") != "" {
		t.Fatal("real Jest pass blocked")
	}
	if EmptyRunReason("node", "opaque project custom check") != "" {
		t.Fatal("opaque explicit command changed")
	}
}
