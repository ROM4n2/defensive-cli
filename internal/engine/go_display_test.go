package engine

import (
	"fmt"
	"strings"
	"testing"
)

func TestGoDisplayOutputFailureDenoising(t *testing.T) {
	var lines []string
	// 50 passing packages with noisy per-test output.
	for i := 0; i < 50; i++ {
		pkg := fmt.Sprintf("example.com/big/ok%02d", i)
		lines = append(lines,
			fmt.Sprintf(`{"Action":"start","Package":"%s"}`, pkg),
			fmt.Sprintf(`{"Action":"run","Package":"%s","Test":"TestPass"}`, pkg),
			fmt.Sprintf(`{"Action":"output","Package":"%s","Test":"TestPass","Output":"=== RUN   TestPass\n"}`, pkg),
			fmt.Sprintf(`{"Action":"output","Package":"%s","Test":"TestPass","Output":"--- PASS: TestPass (0.00s)\n"}`, pkg),
			fmt.Sprintf(`{"Action":"pass","Package":"%s","Test":"TestPass"}`, pkg),
			fmt.Sprintf(`{"Action":"output","Package":"%s","Output":"ok  \t%s\t0.01s\n"}`, pkg, pkg),
			fmt.Sprintf(`{"Action":"pass","Package":"%s"}`, pkg),
		)
	}
	// 1 failing package with a passing sibling test and a failing subtest.
	failPkg := "example.com/big/broken"
	lines = append(lines,
		fmt.Sprintf(`{"Action":"start","Package":"%s"}`, failPkg),
		fmt.Sprintf(`{"Action":"run","Package":"%s","Test":"TestGoodSibling"}`, failPkg),
		fmt.Sprintf(`{"Action":"output","Package":"%s","Test":"TestGoodSibling","Output":"=== RUN   TestGoodSibling\n"}`, failPkg),
		fmt.Sprintf(`{"Action":"output","Package":"%s","Test":"TestGoodSibling","Output":"--- PASS: TestGoodSibling (0.00s)\n"}`, failPkg),
		fmt.Sprintf(`{"Action":"pass","Package":"%s","Test":"TestGoodSibling"}`, failPkg),
		fmt.Sprintf(`{"Action":"run","Package":"%s","Test":"TestParent"}`, failPkg),
		fmt.Sprintf(`{"Action":"output","Package":"%s","Test":"TestParent","Output":"=== RUN   TestParent\n"}`, failPkg),
		fmt.Sprintf(`{"Action":"run","Package":"%s","Test":"TestParent/BadSub"}`, failPkg),
		fmt.Sprintf(`{"Action":"output","Package":"%s","Test":"TestParent/BadSub","Output":"    broken_test.go:12: boom\n"}`, failPkg),
		fmt.Sprintf(`{"Action":"output","Package":"%s","Test":"TestParent/BadSub","Output":"--- FAIL: TestParent/BadSub (0.01s)\n"}`, failPkg),
		fmt.Sprintf(`{"Action":"fail","Package":"%s","Test":"TestParent/BadSub"}`, failPkg),
		fmt.Sprintf(`{"Action":"output","Package":"%s","Test":"TestParent","Output":"--- FAIL: TestParent (0.01s)\n"}`, failPkg),
		fmt.Sprintf(`{"Action":"fail","Package":"%s","Test":"TestParent"}`, failPkg),
		fmt.Sprintf(`{"Action":"output","Package":"%s","Output":"FAIL\t%s\t0.02s\n"}`, failPkg, failPkg),
		fmt.Sprintf(`{"Action":"fail","Package":"%s"}`, failPkg),
	)
	raw := strings.Join(lines, "\n")

	got := GoDisplayOutput([]string{"go", "test", "-json", "./..."}, raw, false)
	for _, want := range []string{
		"go: 1 failed, 50 ok (0 cached, 50 ran)\n",
		"=== RUN   TestParent\n",
		"broken_test.go:12: boom\n",
		"--- FAIL: TestParent/BadSub",
		"FAIL\texample.com/big/broken",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in failure output:\n%s", want, got)
		}
	}
	for _, banned := range []string{"ok00", "ok49", "TestPass", "TestGoodSibling"} {
		if strings.Contains(got, banned) {
			t.Fatalf("expected passing noise %q suppressed:\n%s", banned, got)
		}
	}

	// Explicit -v retains everything.
	verbose := GoDisplayOutput([]string{"go", "test", "-json", "-v", "./..."}, raw, false)
	for _, want := range []string{"ok00", "TestGoodSibling", "broken_test.go:12: boom"} {
		if !strings.Contains(verbose, want) {
			t.Fatalf("verbose output missing %q", want)
		}
	}
}

func TestGoDisplayOutputFailureKeepsUnfinishedPanicAndBuildErrors(t *testing.T) {
	panicStream := strings.Join([]string{
		`{"Action":"start","Package":"x/hang"}`,
		`{"Action":"run","Package":"x/hang","Test":"TestHang"}`,
		`{"Action":"output","Package":"x/hang","Test":"TestHang","Output":"panic: test timed out after 1s\n"}`,
		`{"Action":"output","Package":"x/hang","Output":"FAIL\tx/hang\t1.00s\n"}`,
	}, "\n")
	gotPanic := GoDisplayOutput([]string{"go", "test", "-json", "./..."}, panicStream, false)
	if !strings.Contains(gotPanic, "panic: test timed out after 1s") || !strings.Contains(gotPanic, "go: 1 failed, 0 ok") {
		t.Fatalf("unfinished panic lost:\n%s", gotPanic)
	}

	buildStream := strings.Join([]string{
		`{"Action":"build-output","ImportPath":"x/bad","Output":"# x/bad\n"}`,
		`{"Action":"build-output","ImportPath":"x/bad","Output":"bad/bad.go:5:1: syntax error\n"}`,
		`{"Action":"build-fail","ImportPath":"x/bad"}`,
	}, "\n")
	gotBuild := GoDisplayOutput([]string{"go", "test", "-json", "./..."}, buildStream, false)
	if !strings.Contains(gotBuild, "bad/bad.go:5:1: syntax error") || strings.Contains(gotBuild, "go: 0 failed") {
		t.Fatalf("build error output unexpected:\n%s", gotBuild)
	}

	malformedStream := strings.Join([]string{
		`{"Action":"output","Package":"x/ok","Output":"before\n"}`,
		`{not-valid-json`,
		`{"Action":"output","Package":"x/ok","Output":"after\n"}`,
	}, "\n")
	gotMalformed := GoDisplayOutput([]string{"go", "test", "-json", "./..."}, malformedStream, false)
	if !strings.Contains(gotMalformed, "Go event output withheld") || strings.Contains(gotMalformed, "not-valid-json") || strings.Contains(gotMalformed, "after") {
		t.Fatalf("malformed stream not safely withheld:\n%s", gotMalformed)
	}
}
