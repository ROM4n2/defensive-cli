package structure

import (
	"fmt"
	"strings"
	"testing"
)

func TestSyntaxRejectsCPythonLeaks(t *testing.T) {
	parens := func(n int) string {
		return strings.Repeat("(", n) + "1" + strings.Repeat(")", n)
	}
	indents := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteString(strings.Repeat(" ", i) + "if x:\n")
		}
		b.WriteString(strings.Repeat(" ", n) + "pass\n")
		return b.String()
	}

	cases := []struct {
		name       string
		source     string
		wantLine   int
		wantDetail string
	}{
		{"parens at limit", parens(200), 0, ""},
		{"parens over limit", parens(201), 1, "too many nested parentheses"},
		{"indent at limit", indents(99), 0, ""},
		{"indent over limit", indents(100), 101, "too many levels of indentation"},
		{"decimal at limit", "x=" + strings.Repeat("7", 4300), 0, ""},
		{"decimal over limit", "x=" + strings.Repeat("7", 4301), 1, "Exceeds the limit (4300 digits)"},
		{"empty suite line at EOF", "if True:\n # comment only\n", 2, "expected an indented block"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, problem := ParseSource([]byte(tc.source))
			if tc.wantLine == 0 {
				if problem != nil {
					t.Fatalf("unexpected syntax problem: %+v", problem)
				}
				return
			}
			if problem == nil {
				t.Fatalf("expected syntax problem at line %d", tc.wantLine)
			}
			if problem.Line != tc.wantLine {
				t.Fatalf("line = %d, want %d (%s)", problem.Line, tc.wantLine, problem.Message)
			}
			if !strings.Contains(problem.Message, tc.wantDetail) {
				t.Fatalf("message = %q, want substring %q", problem.Message, tc.wantDetail)
			}
		})
	}
}

func TestSyntaxLinesAndMessages(t *testing.T) {
	cases := []struct {
		source string
		line   int
		detail string
	}{
		{"def broken(:\n", 1, ""},
		{"x = 1\nif x\n", 2, ""},
		{"if True:\n x = 1\n  y = 2\n", 3, ""},
		{"def f():\n    return 'ok'\n", 0, ""},
		{"from __future__ import annotations\n", 0, ""},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("case-%d", i), func(t *testing.T) {
			_, problem := ParseSource([]byte(tc.source))
			if tc.line == 0 {
				if problem != nil {
					t.Fatalf("unexpected problem: %+v", problem)
				}
				return
			}
			if problem == nil || problem.Line != tc.line {
				t.Fatalf("problem = %+v, want line %d", problem, tc.line)
			}
		})
	}
}
