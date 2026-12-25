package cli

import (
	"strings"
	"testing"
)

func TestParseRunArgsFilterAndHints(t *testing.T) {
	var stderr strings.Builder
	parsed, code := parseRunArgs([]string{"./internal/run", "--filter", "TestFoo"}, &stderr)
	if code != 0 || parsed.target == nil || *parsed.target != "./internal/run" || parsed.filter != "TestFoo" {
		t.Fatalf("parse --filter failed: code=%d parsed=%+v stderr=%q", code, parsed, stderr.String())
	}

	stderr.Reset()
	parsed, code = parseRunArgs([]string{"--filter=TestBar"}, &stderr)
	if code != 0 || parsed.target != nil || parsed.filter != "TestBar" {
		t.Fatalf("parse --filter= failed: code=%d parsed=%+v stderr=%q", code, parsed, stderr.String())
	}

	cases := []struct {
		name     string
		args     []string
		wantText string
	}{
		{"missing value", []string{"--filter"}, "--filter requires a pattern"},
		{"flag-like value", []string{"--filter", "-v"}, "must not start with"},
		{"blank value", []string{"--filter="}, "non-empty"},
		{"duplicate", []string{"--filter", "A", "--filter", "B"}, "at most once"},
		{"with acceptance", []string{"--acceptance", "--filter", "A"}, "cannot be combined"},
		{"with discover", []string{"--discover", "--filter", "A"}, "cannot be combined"},
		{"with fresh", []string{"--fresh", "--filter", "A"}, "requires a bare run"},
		{"native -run hint", []string{"./pkg", "-run", "TestFoo"}, "--filter <pattern>"},
		{"native -k hint", []string{"tests/", "-k", "foo"}, "--filter <pattern>"},
		{"native -t hint", []string{"src/", "-t", "bar"}, "--filter <pattern>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stderr.Reset()
			_, code := parseRunArgs(tc.args, &stderr)
			if code != 1 || !strings.Contains(stderr.String(), tc.wantText) {
				t.Fatalf("parseRunArgs(%v): code=%d stderr=%q, want containing %q", tc.args, code, stderr.String(), tc.wantText)
			}
		})
	}
}
