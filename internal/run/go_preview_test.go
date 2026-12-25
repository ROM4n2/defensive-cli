package run

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/internal/config"
)

func TestGoJSONPreviewDecodesBeforeRedaction(t *testing.T) {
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
	preview := newOutputPolicy(config.Config{}).preview([]string{"go", "test", "-json", "."})
	got := preview(0, strings.Repeat("x", goPreviewEventLimit+1))
	if !strings.Contains(got, "withheld") {
		t.Fatalf("oversized event preview = %q", got)
	}
}

func TestGoJSONPreviewTracksActiveParallelPackages(t *testing.T) {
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
	preview := newOutputPolicy(config.Config{}).preview([]string{"go", "test", "-json", "./..."})
	lines := strings.Join([]string{
		`{"Action":"start","Package":"example.com/pkgA"}`,
		`{"Action":"start","Package":"example.com/pkgB"}`,
		`{"Action":"output","Package":"example.com/pkgA","Output":"ok  \texample.com/pkgA\t0.02s\n"}`,
		`{"Action":"pass","Package":"example.com/pkgA"}`,
		`{"Action":"output","Package":"example.com/pkgB","Output":"\n"}`,
	}, "\n") + "\n"
	got := preview(0, lines)
	if got != "running: example.com/pkgB" {
		t.Fatalf("blank line from active pkgB reverted to stale output: got %q, want %q", got, "running: example.com/pkgB")
	}
}
