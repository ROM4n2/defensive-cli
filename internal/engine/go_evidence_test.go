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

func TestNativeGoPackageEvidence(t *testing.T) {
	lines := []string{
		`{"Action":"start","Package":"x/pass"}`,
		`{"Action":"run","Package":"x/pass","Test":"TestOne"}`,
		`{"Action":"pass","Package":"x/pass","Test":"TestOne"}`,
		`{"Action":"output","Package":"x/pass","Output":"ok  \tx/pass\t0.01s\n"}`,
		`{"Action":"pass","Package":"x/pass"}`,
		`{"Action":"start","Package":"x/cached"}`,
		`{"Action":"run","Package":"x/cached","Test":"TestCached"}`,
		`{"Action":"pass","Package":"x/cached","Test":"TestCached"}`,
		`{"Action":"output","Package":"x/cached","Output":"ok  \tx/cached\t(cached)\n"}`,
		`{"Action":"pass","Package":"x/cached"}`,
		`{"Action":"start","Package":"x/zero"}`,
		`{"Action":"output","Package":"x/zero","Output":"ok  \tx/zero\t0.00s [no tests to run]\n"}`,
		`{"Action":"pass","Package":"x/zero"}`,
		`{"Action":"start","Package":"x/fail"}`,
		`{"Action":"run","Package":"x/fail","Test":"TestBoom"}`,
		`{"Action":"fail","Package":"x/fail","Test":"TestBoom"}`,
		`{"Action":"fail","Package":"x/fail"}`,
	}
	got, ok := NativeGoPackageEvidence(strings.Join(lines, "\n"))
	if !ok {
		t.Fatal("expected valid package event stream")
	}
	if p := got["x/pass"]; p.Passed != 1 || !p.OK || p.Failed || p.Cached {
		t.Fatalf("x/pass = %+v", p)
	}
	if p := got["x/cached"]; p.Passed != 1 || !p.OK || p.Failed || !p.Cached {
		t.Fatalf("x/cached = %+v", p)
	}
	if p := got["x/zero"]; p.Passed != 0 || !p.OK || p.Failed || p.Cached {
		t.Fatalf("x/zero = %+v", p)
	}
	if p := got["x/fail"]; p.OK || !p.Failed {
		t.Fatalf("x/fail = %+v", p)
	}
	if _, ok := NativeGoPackageEvidence(`{"Action":"start","Package":"x/incomplete"}`); ok {
		t.Fatal("incomplete stream must fail")
	}
	if _, ok := NativeGoPackageEvidence("plain text"); ok {
		t.Fatal("non-json stream must fail")
	}
}

func TestGoEventLifecycle(t *testing.T) {
	info, ok := GoEventLifecycle(`{"Action":"start","Package":"example.com/pkg","Test":"TestOne","Output":"hello\n"}`)
	if !ok {
		t.Fatal("expected valid event")
	}
	if info.Action != "start" || info.Package != "example.com/pkg" || info.Test != "TestOne" || info.Output != "hello\n" {
		t.Fatalf("unexpected lifecycle info: %+v", info)
	}
	if _, ok := GoEventLifecycle(`{broken`); ok {
		t.Fatal("malformed JSON must return ok=false")
	}
	if _, ok := GoEventLifecycle(`{"Action":"start"}`); ok {
		t.Fatal("event without Package or ImportPath must return ok=false")
	}
}
