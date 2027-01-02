package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

func TestScanGoModMayHaveReplace(t *testing.T) {
	runTestParallel(t)
	cases := []struct {
		name string
		body string
		want bool
	}{
		{
			name: "no-replace",
			body: "module example.com/app\n\ngo 1.22\n\nrequire (\n\texample.com/dep v1.2.3\n)\n\nretract v0.1.0\n",
			want: false,
		},
		{
			name: "module-path-mentions-replace",
			body: "module example.com/replace\n\ngo 1.22\n\nrequire example.com/replace/v2 v2.0.0\n",
			want: false,
		},
		{
			name: "comment-mentions-replace",
			body: "module example.com/app // replace later\n\ngo 1.22\n// replace example.com/dep => ../dep\n",
			want: false,
		},
		{
			name: "quoted-comment-like-string-no-replace",
			body: "module example.com/app\n\ngo 1.22\nrequire \"example.com/a//replace\" v1.0.0\n",
			want: false,
		},
		{
			name: "single-line-local-replace",
			body: "module example.com/app\n\ngo 1.22\n\nreplace example.com/dep => ../dep\n",
			want: true,
		},
		{
			name: "single-line-versioned-replace",
			body: "module example.com/app\n\ngo 1.22\n\nreplace example.com/dep v1.0.0 => example.com/fork v1.1.0\n",
			want: true,
		},
		{
			name: "single-line-replace-crlf-tab",
			body: "module example.com/app\r\n\r\n\treplace\texample.com/dep => ../dep\r\n",
			want: true,
		},
		{
			name: "block-replace",
			body: "module example.com/app\n\ngo 1.22\n\nreplace (\n\texample.com/dep => ../dep\n)\n",
			want: true,
		},
		{
			name: "block-replace-no-space",
			body: "module example.com/app\n\nreplace(\n\texample.com/dep => ../dep\n)\n",
			want: true,
		},
		{
			name: "raw-backtick-string-ambiguous",
			body: "module `example.com/app`\n\ngo 1.22\n",
			want: true,
		},
		{
			name: "unclosed-quote-ambiguous",
			body: "module \"example.com/app\n\ngo 1.22\n",
			want: true,
		},
		{
			name: "block-comment-ambiguous",
			body: "module example.com/app\n/* replace x => y */\n",
			want: true,
		},
		{
			name: "nul-byte-ambiguous",
			body: "module example.com/app\x00\n",
			want: true,
		},
		{
			name: "invalid-utf8-ambiguous",
			body: "module example.com/app\n// \xff\xfe\n",
			want: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scanGoModMayHaveReplace([]byte(tc.body)); got != tc.want {
				t.Fatalf("scanGoModMayHaveReplace(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestHasGoModReplaceDirectiveFileGuards(t *testing.T) {
	runTestParallel(t)
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.mod")
	if !hasGoModReplaceDirective(missing) {
		t.Fatal("missing file must fall back to go mod edit -json")
	}
	clean := filepath.Join(dir, "go.mod")
	if err := os.WriteFile(clean, []byte("module example.com/clean\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if hasGoModReplaceDirective(clean) {
		t.Fatal("clean go.mod should skip go mod edit -json")
	}
	huge := filepath.Join(dir, "huge.mod")
	if err := os.WriteFile(huge, []byte("module example.com/h\n"+strings.Repeat("// ok\n", maxGoModScanBytes/6+10)), 0o644); err != nil {
		t.Fatal(err)
	}
	if !hasGoModReplaceDirective(huge) {
		t.Fatal("oversize go.mod must fall back to go mod edit -json")
	}
}

func gomodTestGit(t *testing.T, repo string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestProbeGoInputsWithSessionReplaceAndNoReplace(t *testing.T) {
	runTestParallel(t)
	for _, tc := range []struct {
		name  string
		goMod string
		extra map[string]string
	}{
		{
			name:  "no-replace",
			goMod: "module example.com/noreplace\n\ngo 1.22\n",
		},
		{
			name:  "local-replace",
			goMod: "module example.com/localrep\n\ngo 1.22\n\nrequire example.com/sub v0.0.0\n\nreplace example.com/sub => ./sub\n",
			extra: map[string]string{
				"sub/go.mod": "module example.com/sub\n\ngo 1.22\n",
				"sub/sub.go": "package sub\n",
			},
		},
		{
			name:  "versioned-replace",
			goMod: "module example.com/verrep\n\ngo 1.22\n\nreplace example.com/old v1.0.0 => example.com/new v1.1.0\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			gomodTestGit(t, repo, "init", "-q", "-b", "main")
			gomodTestGit(t, repo, "config", "user.name", "Test")
			gomodTestGit(t, repo, "config", "user.email", "test@example.invalid")
			if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte(tc.goMod), 0o644); err != nil {
				t.Fatal(err)
			}
			for rel, body := range tc.extra {
				full := filepath.Join(repo, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			gomodTestGit(t, repo, "add", "-A")
			gomodTestGit(t, repo, "commit", "-q", "-m", "init")

			session := git.NewWorktreeSnapshotSession(repo)
			defer session.Close()
			if _, ok := session.TreeHash(); !ok {
				t.Fatal("session.TreeHash failed")
			}
			invs := []invocation{{Argv: []string{"go", "test", "-count=1", "./..."}}}
			end := time.Now().Add(10 * time.Second)
			gotWith, okWith := probeGoInputsWithSession(repo, invs, end, session)
			gotWithout, okWithout := probeGoInputs(repo, invs, end)
			if !okWith || !okWithout || len(gotWith) != len(gotWithout) {
				t.Fatalf("probeGoInputsWithSession ok=%v len=%d vs without ok=%v len=%d", okWith, len(gotWith), okWithout, len(gotWithout))
			}
		})
	}
}
