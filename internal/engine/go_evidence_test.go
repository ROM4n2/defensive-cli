package engine

import (
	"fmt"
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
	fullCached := strings.Join([]string{start, run, pass, cache, end}, "\n")
	if got := GoDisplayOutput([]string{"go", "test", "-json", "./..."}, fullCached, true); got != "go: 1/1 ok (1 cached, 0 ran)\n" {
		t.Fatalf("compact cache output = %q", got)
	}
	if got := GoDisplayOutput([]string{"go", "test", "-json", "./..."}, cache, true); !strings.Contains(got, "Go event output withheld") {
		t.Fatalf("incomplete stream should withhold output, got %q", got)
	}
	if got := GoDisplayOutput([]string{"go", "test", "-json", "-v", "./..."}, fullCached, true); !strings.Contains(got, "ok  p (cached)") {
		t.Fatalf("verbose mode should retain full output, got %q", got)
	}
}

func TestGoDisplayOutputCompactsLargeSuitesToOneLine(t *testing.T) {
	var lines []string
	for i := 0; i < 150; i++ {
		pkg := fmt.Sprintf("example.com/big/pkg%03d", i)
		lines = append(lines,
			fmt.Sprintf(`{"Action":"start","Package":"%s"}`, pkg),
			fmt.Sprintf(`{"Action":"run","Package":"%s","Test":"TestOne"}`, pkg),
			fmt.Sprintf(`{"Action":"pass","Package":"%s","Test":"TestOne"}`, pkg),
		)
		if i < 120 {
			lines = append(lines, fmt.Sprintf(`{"Action":"output","Package":"%s","Output":"ok  \t%s\t(cached)\n"}`, pkg, pkg))
		} else {
			lines = append(lines, fmt.Sprintf(`{"Action":"output","Package":"%s","Output":"ok  \t%s\t0.01s\n"}`, pkg, pkg))
		}
		lines = append(lines, fmt.Sprintf(`{"Action":"pass","Package":"%s"}`, pkg))
	}
	lines = append(lines,
		`{"Action":"start","Package":"example.com/big/notests"}`,
		`{"Action":"output","Package":"example.com/big/notests","Output":"?   \texample.com/big/notests\t[no test files]\n"}`,
		`{"Action":"skip","Package":"example.com/big/notests"}`,
	)
	got := GoDisplayOutput([]string{"go", "test", "-json", "./..."}, strings.Join(lines, "\n"), true)
	want := "go: 150/151 ok (120 cached, 30 ran, 1 no-tests)\n"
	if got != want {
		t.Fatalf("150-pkg output = %q, want %q", got, want)
	}
	if strings.Contains(got, "(cached)") {
		t.Fatalf("compact summary must not emit literal '(cached)': %q", got)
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
