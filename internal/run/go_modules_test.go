package run

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func seedMultiModulePlatformRepo(t *testing.T, tomlBody string) string {
	t.Helper()
	root := t.TempDir()
	runGitCmd(t, root, "init", "-b", "main")
	runGitCmd(t, root, "config", "user.name", "Test")
	runGitCmd(t, root, "config", "user.email", "test@example.invalid")

	writeGoWorkFile(t, root, "go.mod", "module example.com/root\n\ngo 1.24\n")
	writeGoWorkFile(t, root, "alpha/alpha.go", "package alpha\nfunc One() int { return 1 }\n")
	writeGoWorkFile(t, root, "alpha/alpha_test.go", "package alpha\nimport \"testing\"\nfunc TestOne(t *testing.T) { if One() != 1 { t.Fatal() } }\n")
	writeGoWorkFile(t, root, "beta/beta.go", "package beta\nfunc Two() int { return 2 }\n")
	writeGoWorkFile(t, root, "beta/beta_test.go", "package beta\nimport \"testing\"\nfunc TestTwo(t *testing.T) { if Two() != 2 { t.Fatal() } }\n")
	writeGoWorkFile(t, root, "desktop-native/go.mod", "module example.com/desktop-native\n\ngo 1.24\n")
	writeGoWorkFile(t, root, "desktop-native/win_test.go", "package desktop\nimport \"testing\"\nfunc TestWinOnly(t *testing.T) { t.Fatal(\"windows only\") }\n")
	writeGoWorkFile(t, root, ".dfs.toml", tomlBody)

	runGitCmd(t, root, "add", "-A")
	runGitCmd(t, root, "commit", "-qm", "seed multi-module repo")
	return root
}

func TestGoModulesPlatformFilterRunReuseImpactAndFallback(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")

	root := seedMultiModulePlatformRepo(t, `
[tests]
command = ["go", "test", "./..."]

[[tests.go_modules]]
path = "desktop-native"
platforms = ["windows"]
reason = "Windows-only native UI"
`)
	opts := Options{ExplicitCwd: root, hostOS: "linux", hostArch: "amd64"}

	// 1. Cold bare run succeeds while skipping failing desktop-native.
	first := Run(opts)
	if first.ExitCode != 0 || first.Kind != KindVerified {
		t.Fatalf("first run = %+v, want verified", first)
	}
	if len(first.SkippedModules) != 1 || first.SkippedModules[0].Path != "desktop-native" || !strings.Contains(first.SkippedModules[0].Reason, "Windows-only native UI; requires windows (host=linux/amd64)") {
		t.Fatalf("first SkippedModules = %+v", first.SkippedModules)
	}
	gitDir := filepath.Join(root, ".git")
	rec := storage.Load(storage.StatePath(gitDir))
	if len(rec.SkippedModules) != 1 || rec.SkippedModules[0].Path != "desktop-native" {
		t.Fatalf("stored receipt SkippedModules = %+v", rec.SkippedModules)
	}

	// 2. Second bare run reuses full cache and keeps SkippedModules in Result and receipt.
	second := Run(opts)
	if second.ExitCode != 0 || second.Kind != KindReused {
		t.Fatalf("second run = %+v, want reused", second)
	}
	if !reflect.DeepEqual(second.SkippedModules, first.SkippedModules) {
		t.Fatalf("reused SkippedModules = %+v, want %+v", second.SkippedModules, first.SkippedModules)
	}
	rec = storage.Load(storage.StatePath(gitDir))
	if len(rec.SkippedModules) != 1 || rec.SkippedModules[0].Path != "desktop-native" {
		t.Fatalf("reused receipt SkippedModules = %+v", rec.SkippedModules)
	}

	// 3. Impact inspect text + JSON report only active module and skipped_modules.
	impText := InspectImpact(opts)
	if impText.ExitCode != 0 || !strings.Contains(strings.Join(impText.Lines, "\n"), "Skipped modules: desktop-native") {
		t.Fatalf("InspectImpact text = %+v", impText)
	}
	impJSONRes := InspectImpactJSON(opts)
	if impJSONRes.ExitCode != 0 {
		t.Fatalf("InspectImpactJSON failed: %+v", impJSONRes)
	}
	var payload inspectImpactJSONPayload
	if err := json.Unmarshal([]byte(impJSONRes.JSON), &payload); err != nil {
		t.Fatalf("decode InspectImpactJSON: %v\n%s", err, impJSONRes.JSON)
	}
	if !reflect.DeepEqual(payload.Modules, []string{"."}) || len(payload.SkippedModules) != 1 || payload.SkippedModules[0].Path != "desktop-native" {
		t.Fatalf("InspectImpactJSON modules=%v skipped=%+v", payload.Modules, payload.SkippedModules)
	}

	// 4. Editing a root package runs impact selection on active module and keeps SkippedModules.
	writeGoWorkFile(t, root, "alpha/alpha.go", "package alpha\nfunc One() int { return 1 }\n// edit\n")
	impRun := Run(opts)
	if impRun.ExitCode != 0 || impRun.Kind != KindVerified || !strings.HasPrefix(impRun.Scope, "impact:") {
		t.Fatalf("impact run = %+v, want impact verified", impRun)
	}
	if len(impRun.SkippedModules) != 1 || impRun.SkippedModules[0].Path != "desktop-native" {
		t.Fatalf("impact SkippedModules = %+v", impRun.SkippedModules)
	}

	// 5. Editing a file inside skipped module falls back safely to active module while still skipping it.
	writeGoWorkFile(t, root, "desktop-native/note.txt", "touch\n")
	fbRun := Run(opts)
	if fbRun.ExitCode != 0 || fbRun.Kind != KindVerified || fbRun.Scope != "all" {
		t.Fatalf("fallback run = %+v, want full verified", fbRun)
	}
	if len(fbRun.SkippedModules) != 1 || fbRun.SkippedModules[0].Path != "desktop-native" {
		t.Fatalf("fallback SkippedModules = %+v", fbRun.SkippedModules)
	}
}

func TestGoModulesPlatformFilterReuseFullAndResume(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")

	reuseRoot := seedMultiModulePlatformRepo(t, `
[tests]
command = ["go", "test", "./..."]
reuse_full = true

[[tests.go_modules]]
path = "desktop-native"
platforms = ["windows"]
`)
	opts := Options{ExplicitCwd: reuseRoot, hostOS: "linux", hostArch: "amd64"}
	first := Run(opts)
	if first.ExitCode != 0 || first.Kind != KindVerified || len(first.SkippedModules) != 1 {
		t.Fatalf("reuse_full first = %+v", first)
	}
	second := Run(opts)
	if second.ExitCode != 0 || second.Kind != KindReused || len(second.SkippedModules) != 1 {
		t.Fatalf("reuse_full second = %+v", second)
	}

	resumeRoot := seedMultiModulePlatformRepo(t, `
[tests]
command = ["go", "test", "./..."]
resume = true

[[tests.go_modules]]
path = "desktop-native"
platforms = ["windows"]
`)
	resumeRes := Run(Options{ExplicitCwd: resumeRoot, hostOS: "linux", hostArch: "amd64"})
	if resumeRes.ExitCode != 0 || resumeRes.Kind != KindVerified || len(resumeRes.SkippedModules) != 1 {
		t.Fatalf("resume run = %+v", resumeRes)
	}
	rec := storage.Load(storage.StatePath(filepath.Join(resumeRoot, ".git")))
	if len(rec.SkippedModules) != 1 || rec.SkippedModules[0].Path != "desktop-native" {
		t.Fatalf("resume receipt SkippedModules = %+v", rec.SkippedModules)
	}
}

func TestGoModulesPlatformFilterGoWorkActiveOnly(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "")

	root := seedMultiModulePlatformRepo(t, `
[tests]
command = ["go", "test", "./..."]

[[tests.go_modules]]
path = "desktop-native"
platforms = ["windows"]
`)
	// go.work intentionally lists only "." and omits platform-skipped desktop-native.
	writeGoWorkFile(t, root, "go.work", "go 1.24\n\nuse .\n")
	runGitCmd(t, root, "add", "go.work")
	runGitCmd(t, root, "commit", "-qm", "add go.work covering active module only")

	linuxRes := Run(Options{ExplicitCwd: root, hostOS: "linux", hostArch: "amd64"})
	if linuxRes.ExitCode != 0 || linuxRes.Kind != KindVerified || len(linuxRes.SkippedModules) != 1 {
		t.Fatalf("linux go.work run = %+v", linuxRes)
	}
}

func TestGoModulesPlatformFilterFailClosed(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")

	badPathRoot := seedMultiModulePlatformRepo(t, `
[tests]
command = ["go", "test", "./..."]

[[tests.go_modules]]
path = "missing-mod"
platforms = ["windows"]
`)
	badRes := Run(Options{ExplicitCwd: badPathRoot, hostOS: "linux", hostArch: "amd64"})
	if badRes.ExitCode != 1 || badRes.Kind != KindBlocked || !strings.Contains(badRes.Reason, "does not match") {
		t.Fatalf("bad path = %+v", badRes)
	}

	allSkipRoot := seedMultiModulePlatformRepo(t, `
[tests]
command = ["go", "test", "./..."]

[[tests.go_modules]]
path = "."
platforms = ["windows"]

[[tests.go_modules]]
path = "desktop-native"
platforms = ["windows"]
`)
	allSkipRes := Run(Options{ExplicitCwd: allSkipRoot, hostOS: "linux", hostArch: "amd64"})
	if allSkipRes.ExitCode != 1 || allSkipRes.Kind != KindBlocked || !strings.Contains(allSkipRes.Reason, "cannot verify zero modules") {
		t.Fatalf("all skipped = %+v", allSkipRes)
	}

	nonGoRoot := t.TempDir()
	runGitCmd(t, nonGoRoot, "init", "-b", "main")
	writeGoWorkFile(t, nonGoRoot, ".dfs.toml", `
[tests]
command = ["pytest", "-q"]

[[tests.go_modules]]
path = "desktop-native"
platforms = ["windows"]
`)
	nonGoRes := Run(Options{ExplicitCwd: nonGoRoot, hostOS: "linux", hostArch: "amd64"})
	if nonGoRes.ExitCode != 1 || nonGoRes.Kind != KindBlocked || !strings.Contains(nonGoRes.Reason, "requires a Go test command") {
		t.Fatalf("non-go = %+v", nonGoRes)
	}
}
