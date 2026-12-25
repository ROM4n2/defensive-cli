package engine

import (
	"reflect"
	"strings"
	"testing"
)

func TestValidateFilterPattern(t *testing.T) {
	for _, valid := range []string{"TestFoo", "TestA/Sub_1", "foo or bar", "a.*b", "test_case_1"} {
		if err := ValidateFilterPattern(valid); err != nil {
			t.Errorf("ValidateFilterPattern(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "   ", "\t", "-v", "--run=x", "foo\nbar", "foo\rbar", "foo\x00bar"} {
		if err := ValidateFilterPattern(invalid); err == nil {
			t.Errorf("ValidateFilterPattern(%q) expected error, got nil", invalid)
		}
	}
}

func TestApplyFilterCrossLanguageMatrix(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		pattern  string
		detected string
		want     []string
	}{
		{
			name:    "go test root",
			argv:    []string{"go", "test", "./..."},
			pattern: "TestFoo",
			want:    []string{"go", "test", "-run", "TestFoo", "./..."},
		},
		{
			name:    "go test -C before test and -args after",
			argv:    []string{"go", "-C", "sub", "test", "./pkg", "-args", "-flag"},
			pattern: "TestBar",
			want:    []string{"go", "-C", "sub", "test", "-run", "TestBar", "./pkg", "-args", "-flag"},
		},
		{
			name:    "pytest plain",
			argv:    []string{"pytest", "-q"},
			pattern: "test_math",
			want:    []string{"pytest", "-q", "-k", "test_math"},
		},
		{
			name:    "python -m pytest with double dash",
			argv:    []string{"python", "-m", "pytest", "tests/test_a.py", "--", "extra"},
			pattern: "test_one",
			want:    []string{"python", "-m", "pytest", "tests/test_a.py", "-k", "test_one", "--", "extra"},
		},
		{
			name:    "vitest direct",
			argv:    []string{"vitest", "run"},
			pattern: "adds numbers",
			want:    []string{"vitest", "run", "-t", "adds numbers"},
		},
		{
			name:    "npx vitest with double dash",
			argv:    []string{"npx", "vitest", "run", "src/a.test.ts", "--", "--reporter=json"},
			pattern: "adds",
			want:    []string{"npx", "vitest", "run", "src/a.test.ts", "-t", "adds", "--", "--reporter=json"},
		},
		{
			name:    "pnpm exec jest",
			argv:    []string{"pnpm", "exec", "jest", "tests/a.test.js"},
			pattern: "works",
			want:    []string{"pnpm", "exec", "jest", "tests/a.test.js", "-t", "works"},
		},
		{
			name:    "node direct vitest entry",
			argv:    []string{"node", "node_modules/vitest/vitest.mjs", "run"},
			pattern: "ok",
			want:    []string{"node", "node_modules/vitest/vitest.mjs", "run", "-t", "ok"},
		},
		{
			name:    "node native --test",
			argv:    []string{"node", "--test", "tests/a.test.js"},
			pattern: "my test",
			want:    []string{"node", "--test", "--test-name-pattern=my test", "tests/a.test.js"},
		},
		{
			name:     "npm test wrapping vitest",
			argv:     []string{"npm", "test", "--silent"},
			pattern:  "adds",
			detected: "vitest",
			want:     []string{"npm", "test", "--silent", "--", "-t", "adds"},
		},
		{
			name:     "npm test wrapping jest with existing --",
			argv:     []string{"npm", "test", "--", "--ci"},
			pattern:  "adds",
			detected: "jest",
			want:     []string{"npm", "test", "--", "--ci", "-t", "adds"},
		},
		{
			name:     "pnpm test wrapping jest",
			argv:     []string{"pnpm", "test"},
			pattern:  "adds",
			detected: "jest",
			want:     []string{"pnpm", "test", "-t", "adds"},
		},
		{
			name:     "yarn test wrapping node --test",
			argv:     []string{"yarn", "test"},
			pattern:  "adds",
			detected: "node --test",
			want:     []string{"yarn", "test", "--test-name-pattern=adds"},
		},
		{
			name:     "npm test wrapping node --test",
			argv:     []string{"npm", "test"},
			pattern:  "adds",
			detected: "node --test",
			want:     []string{"npm", "test", "--", "--test-name-pattern=adds"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ApplyFilter(tc.argv, tc.pattern, tc.detected)
			if err != nil {
				t.Fatalf("ApplyFilter(%v, %q, %q) unexpected error: %v", tc.argv, tc.pattern, tc.detected, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ApplyFilter = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestApplyFilterFailsClosedOnConflictsAndUnsupportedCommands(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		pattern  string
		detected string
		wantErr  string
	}{
		{"go existing -run", []string{"go", "test", "-run", "Old", "./..."}, "New", "", "already specifies"},
		{"go existing -run=", []string{"go", "test", "-run=Old", "./..."}, "New", "", "already specifies"},
		{"go existing -test.run=", []string{"go", "test", "-test.run=Old", "./..."}, "New", "", "already specifies"},
		{"pytest existing -k", []string{"pytest", "-q", "-k", "old"}, "new", "", "already specifies"},
		{"pytest existing -k=", []string{"pytest", "-k=old"}, "new", "", "already specifies"},
		{"pytest attached -kexpr", []string{"pytest", "-kold"}, "new", "", "already specifies"},
		{"vitest existing -t", []string{"vitest", "run", "-t", "old"}, "new", "", "already specifies"},
		{"jest existing --testNamePattern", []string{"jest", "--testNamePattern=old"}, "new", "", "already specifies"},
		{"node --test existing pattern", []string{"node", "--test", "--test-name-pattern=old"}, "new", "", "already specifies"},
		{"npm test unknown runner", []string{"npm", "test"}, "foo", "", "not supported"},
		{"opaque make test", []string{"make", "test"}, "foo", "", "not supported"},
		{"opaque script", []string{"./scripts/run.sh"}, "foo", "", "not supported"},
		{"go non-test subcommand", []string{"go", "vet", "./..."}, "foo", "", "not supported"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ApplyFilter(tc.argv, tc.pattern, tc.detected)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ApplyFilter(%v) = (%v, %v), want error containing %q", tc.argv, got, err, tc.wantErr)
			}
		})
	}
}
