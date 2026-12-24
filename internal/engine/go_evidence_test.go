package engine

import (
	"reflect"
	"strings"
	"testing"
)

func TestNativeGoEvidence(t *testing.T) {
	start := `{"Action":"start","Package":"p"}`
	run := `{"Action":"run","Package":"p","Test":"TestActual"}`
	pass := `{"Action":"pass","Package":"p","Test":"TestActual"}`
	end := `{"Action":"pass","Package":"p"}`
	skip := `{"Action":"skip","Package":"p","Test":"TestActual"}`
	output := `{"Action":"output","Package":"p","Output":"ok  p 0.01s\n"}`
	cache := `{"Action":"output","Package":"p","Output":"ok  p (cached)\n"}`
	other := `{"Action":"skip","Package":"no-tests"}`
	fake := `{"Action":"output","Package":"p","Output":"--- PASS: TestFake\n"}`
	for _, tc := range []struct {
		name  string
		lines []string
		count int
		valid bool
	}{
		{"passed", []string{start, run, pass, output, end}, 1, true},
		{"cached", []string{start, run, pass, cache, end, other}, 1, true},
		{"skipped", []string{start, run, skip, output, end}, 0, true},
		{"no-match", []string{start, output, end}, 0, true},
		{"just-output", []string{start, fake, end}, 0, true},
		{"plain-ok", []string{"ok  p 0.01s"}, 0, false},
		{"missing-run", []string{start, pass, end}, 0, true},
		{"incomplete", []string{start, run, pass}, 0, false},
		{"empty", nil, 0, false},
		{"malformed", []string{start, run, pass, end, "{"}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := NativeGoEvidence(strings.Join(tc.lines, "\n"))
			if got.Passed != tc.count || got.Valid != tc.valid {
				t.Fatalf("evidence=%+v", got)
			}
		})
	}
	if got := GoDisplayOutput([]string{"go", "test", "-json", "./..."}, cache, true); got != "ok  p (cached)\n" {
		t.Fatalf("cache output = %q", got)
	}
}

func TestNativeGoTestCommandPreservesFlags(t *testing.T) {
	for _, tc := range []struct{ in, want []string }{
		{[]string{"go", "test", "-run", "^TestX$", "./..."}, []string{"go", "test", "-json", "-run", "^TestX$", "./..."}},
		{[]string{"go", "-C", "nested", "test", "./...", "-args", "-json"}, []string{"go", "-C", "nested", "test", "-json", "./...", "-args", "-json"}},
		{[]string{"go", "-C=nested", "test", "-json", "."}, []string{"go", "-C=nested", "test", "-json", "."}},
		{[]string{"go", "list", "./..."}, []string{"go", "list", "./..."}},
		{[]string{"custom", "test", "./..."}, []string{"custom", "test", "./..."}},
	} {
		if got := TestCommand(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%v=>%v want %v", tc.in, got, tc.want)
		}
	}
}
