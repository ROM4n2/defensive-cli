package run

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
)

func TestGoJSONPreviewDecodesBeforeRedaction(t *testing.T) {
	runTestParallel(t)
	policy := newOutputPolicy(config.Config{})
	preview := policy.preview([]string{"go", "test", "-json", "./..."})
	event := func(output string) string {
		b, err := json.Marshal(map[string]string{"Action": "output", "Package": "example.com/p", "Test": "TestFixture", "Output": output})
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	secret := "sk-" + strings.Repeat("X", 30)
	begin := "-----" + "BEGIN RSA PRIVATE KEY-----"
	end := "-----" + "END RSA PRIVATE KEY-----"
	body := "synthetic-private-body-xyz"
	for _, msg := range []string{event("ordinary diagnostic\n"), event(secret + "\n"), event(begin + "\n"), event(body + "\n"), event(end + "\n"), event("useful failure\n")} {
		// Deliberately fragment raw JSON, including escaped output strings.
		for i := 0; i < len(msg); i += 7 {
			last := min(i+7, len(msg))
			safe := preview(0, msg[i:last])
			for _, value := range []string{secret, begin, end, body} {
				if strings.Contains(safe, value) {
					t.Fatal("native event leaked a known secret")
				}
			}
			if strings.Contains(safe, `"Action"`) {
				t.Fatalf("raw native metadata escaped preview: %q", safe)
			}
		}
	}
	if got := preview(0, event("finished\n")); got != "finished" {
		t.Fatalf("lost useful output: %q", got)
	}
	if got := preview(1, "compiler diagnostic\n"); got != "compiler diagnostic" {
		t.Fatalf("lost stderr: %q", got)
	}
	if got := preview(0, "{broken}\n"+event(body+"\n")); !strings.Contains(got, "withheld") || strings.Contains(got, body) {
		t.Fatalf("lost event did not fail closed: %q", got)
	}
}

func TestGoJSONPreviewBoundsIncompleteEvents(t *testing.T) {
	runTestParallel(t)
	preview := newOutputPolicy(config.Config{}).preview([]string{"go", "test", "-json", "."})
	got := preview(0, strings.Repeat("x", goPreviewEventLimit+1))
	if !strings.Contains(got, "withheld") {
		t.Fatalf("oversized event preview = %q", got)
	}
}

func TestGoJSONPreviewTracksActiveParallelPackages(t *testing.T) {
	runTestParallel(t)
	preview := newOutputPolicy(config.Config{}).preview([]string{"go", "test", "-json", "./..."})
	lines := strings.Join([]string{
		`{"Action":"start","Package":"example.com/pkgA"}`,
		`{"Action":"start","Package":"example.com/pkgB"}`,
		`{"Action":"output","Package":"example.com/pkgA","Output":"ok  \texample.com/pkgA\t0.02s\n"}`,
		`{"Action":"pass","Package":"example.com/pkgA"}`,
	}, "\n") + "\n"
	got := preview(0, lines)
	if !strings.Contains(got, "example.com/pkgB") {
		t.Fatalf("expected active package pkgB in preview, got %q", got)
	}
	if strings.Contains(got, "ok  \texample.com/pkgA") {
		t.Fatalf("preview froze on completed package pkgA: %q", got)
	}
	// Malformed JSON still fails closed even after active packages were tracked.
	broken := preview(0, "{broken}\n")
	if !strings.Contains(broken, "withheld") || strings.Contains(broken, "pkgB") {
		t.Fatalf("malformed event did not withhold preview safely: %q", broken)
	}
}

func TestGoJSONPreviewBlankLineFromActivePackageDoesNotShowStaleCompleted(t *testing.T) {
	runTestParallel(t)
	preview := newOutputPolicy(config.Config{}).preview([]string{"go", "test", "-json", "./..."})
	lines := strings.Join([]string{
		`{"Action":"start","Package":"example.com/pkgA"}`,
		`{"Action":"start","Package":"example.com/pkgB"}`,
		`{"Action":"output","Package":"example.com/pkgA","Output":"ok  \texample.com/pkgA\t0.02s\n"}`,
		`{"Action":"pass","Package":"example.com/pkgA"}`,
		`{"Action":"output","Package":"example.com/pkgB","Output":"\n"}`,
	}, "\n") + "\n"
	got := preview(0, lines)
	if got != "running (1 done, 1 active): example.com/pkgB" {
		t.Fatalf("blank line from active pkgB reverted to stale output: got %q, want %q", got, "running (1 done, 1 active): example.com/pkgB")
	}
}

func TestGoJSONPreviewStructuredStatesAndFirstFailureRedaction(t *testing.T) {
	runTestParallel(t)
	policy := newOutputPolicy(config.Config{})
	preview, signalFn := policy.previewWithSignal([]string{"go", "test", "-json", "./..."})
	secret := "sk-" + strings.Repeat("M", 30)

	// Start two packages, finish pkgA cleanly -> running pkgB with counter first.
	preview(0, strings.Join([]string{
		`{"Action":"start","Package":"example.com/pkgA"}`,
		`{"Action":"start","Package":"example.com/pkgB"}`,
		`{"Action":"pass","Package":"example.com/pkgA"}`,
	}, "\n")+"\n")
	sig, detail := signalFn()
	if sig != HeartbeatRoutine || detail != "running (1 done, 1 active): example.com/pkgB" {
		t.Fatalf("after pkgA pass: sig=%v detail=%q", sig, detail)
	}

	// Failure in pkgB exposes first redacted failure signal exactly once as HeartbeatFailure.
	preview(0, `{"Action":"output","Package":"example.com/pkgB","Test":"TestBoom","Output":"--- FAIL: TestBoom token=`+secret+`\n"}`+"\n")
	preview(0, `{"Action":"fail","Package":"example.com/pkgB","Test":"TestBoom"}`+"\n")
	sig, detail = signalFn()
	if sig != HeartbeatFailure || !strings.Contains(detail, "FAIL") || strings.Contains(detail, secret) {
		t.Fatalf("on first failure: sig=%v detail=%q", sig, detail)
	}

	// Subsequent snapshot while pkgB is still active returns routine summary noting failures seen.
	sig, detail = signalFn()
	if sig != HeartbeatRoutine || !strings.Contains(detail, "failures seen") {
		t.Fatalf("after failure reported: sig=%v detail=%q", sig, detail)
	}

	// Idle gap between packages (len(running)==0 && donePkgs>0) must stay HeartbeatRoutine:
	// go test -json emits "start" lazily for sequential -p=1 / compiling packages.
	preview(0, `{"Action":"fail","Package":"example.com/pkgB"}`+"\n")
	preview(0, `{"Action":"output","Package":"example.com/pkgB","Output":"FAIL\texample.com/pkgB\t1.00s\n"}`+"\n")
	sig, detail = signalFn()
	if sig != HeartbeatRoutine || detail != "2 package(s) done (1 failed); building/waiting for next package or exit" {
		t.Fatalf("during idle gap after pkgB fail: sig=%v detail=%q", sig, detail)
	}

	// Malformed JSON still fails closed as HeartbeatWithheld.
	preview(0, "{broken}\n")
	sig, detail = signalFn()
	if sig != HeartbeatWithheld || !strings.Contains(detail, "withheld") {
		t.Fatalf("after malformed json: sig=%v detail=%q", sig, detail)
	}
}

func TestGoJSONPreviewRedactsSecretsInTestIdentifierAndPropagatesInnerWithhold(t *testing.T) {
	runTestParallel(t)
	secret := "sk-" + strings.Repeat("N", 30)

	// Subtest name containing a secret must be redacted even without a --- FAIL: Output line.
	policy := newOutputPolicy(config.Config{})
	preview, signalFn := policy.previewWithSignal([]string{"go", "test", "-json", "./..."})
	preview(0, `{"Action":"start","Package":"example.com/pkgS"}`+"\n")
	preview(0, `{"Action":"fail","Package":"example.com/pkgS","Test":"TestSub/`+secret+`"}`+"\n")
	sig, detail := signalFn()
	if sig != HeartbeatFailure || strings.Contains(detail, secret) || !strings.Contains(detail, "[REDACTED:") {
		t.Fatalf("secret in event.Test leaked or lost failure signal: sig=%v detail=%q", sig, detail)
	}

	// Inner leak.Preview withhold (e.g. oversized partial line) propagates to HeartbeatWithheld.
	policy2 := newOutputPolicy(config.Config{})
	preview2, signalFn2 := policy2.previewWithSignal([]string{"go", "test", "-json", "./..."})
	preview2(0, `{"Action":"start","Package":"example.com/pkgW"}`+"\n")
	preview2(0, `{"Action":"output","Package":"example.com/pkgW","Output":"`+strings.Repeat("a", 20000)+`"}`+"\n")
	sig2, detail2 := signalFn2()
	if sig2 != HeartbeatWithheld || !strings.Contains(detail2, "withheld") {
		t.Fatalf("inner preview withhold did not propagate to HeartbeatWithheld: sig=%v detail=%q", sig2, detail2)
	}
}

func TestGoJSONPreviewCompactsLongModulePathsWithoutTruncatingCounters(t *testing.T) {
	runTestParallel(t)
	running := map[string]bool{
		"github.com/ROM4n2/defensive-cli/internal/run": true,
		"github.com/ROM4n2/defensive-cli/tests/e2e":    true,
	}
	got := formatActivePackages(running, 20, 0, false)
	want := "running (20 done, 2 active): internal/run, tests/e2e"
	if got != want {
		t.Fatalf("formatActivePackages = %q, want %q", got, want)
	}
	if len(got) > 80 {
		t.Fatalf("compact active package line exceeds 80 chars (%d): %q", len(got), got)
	}
}

func TestCompactGoPkgNameStripsMajorVersionSuffix(t *testing.T) {
	runTestParallel(t)
	cases := []struct {
		pkg  string
		want string
	}{
		{"github.com/ROM4n2/defensive-cli/v5/internal/run", "internal/run"},
		{"github.com/ROM4n2/defensive-cli/v5/tests/e2e", "tests/e2e"},
		{"github.com/org/repo/v12/pkg/api", "pkg/api"},
		{"github.com/org/repo/v1/api", "v1/api"},
		{"github.com/org/repo/views/home", "views/home"},
		{"github.com/ROM4n2/defensive-cli/v5", "v5"},
		{"example.com/pkgB", "example.com/pkgB"},
	}
	for _, tc := range cases {
		if got := compactGoPkgName(tc.pkg); got != tc.want {
			t.Errorf("compactGoPkgName(%q) = %q, want %q", tc.pkg, got, tc.want)
		}
	}
	for _, bad := range []string{"v0", "v1", "v02", "v", "views", "v5beta"} {
		if isGoMajorVersionSegment(bad) {
			t.Errorf("isGoMajorVersionSegment(%q) = true, want false", bad)
		}
	}
}
