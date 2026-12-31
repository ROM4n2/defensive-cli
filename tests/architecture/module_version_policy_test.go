package architecture

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	cliVersionPattern   = regexp.MustCompile(`(?m)^var version = "([^"]+)"$`)
	majorSuffixPattern  = regexp.MustCompile(`/v([0-9]+)$`)
)

func validateModuleVersionSuffix(modulePath, semver string) error {
	majorText, _, ok := strings.Cut(semver, ".")
	if !ok || majorText == "" {
		return fmt.Errorf("invalid semver %q: missing major version", semver)
	}
	major, err := strconv.Atoi(majorText)
	if err != nil || major < 0 {
		return fmt.Errorf("invalid semver %q: bad major version %q", semver, majorText)
	}
	if major >= 2 {
		want := fmt.Sprintf("/v%d", major)
		if !strings.HasSuffix(modulePath, want) {
			return fmt.Errorf("module path %q must end with %q for version %s", modulePath, want, semver)
		}
		return nil
	}
	if match := majorSuffixPattern.FindStringSubmatch(modulePath); match != nil {
		suffixMajor, convErr := strconv.Atoi(match[1])
		if convErr == nil && suffixMajor >= 2 {
			return fmt.Errorf("module path %q must not carry /v%d suffix for version %s", modulePath, suffixMajor, semver)
		}
	}
	return nil
}

func TestModulePathMatchesCLIMajorVersion(t *testing.T) {
	root := moduleRoot(t)
	module, err := readModule(root)
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	cliBody, err := os.ReadFile(filepath.Join(root, "internal", "cli", "cli.go"))
	if err != nil {
		t.Fatalf("read internal/cli/cli.go: %v", err)
	}
	match := cliVersionPattern.FindSubmatch(cliBody)
	if len(match) != 2 {
		t.Fatalf("could not extract var version from internal/cli/cli.go")
	}
	version := string(match[1])
	if err := validateModuleVersionSuffix(module, version); err != nil {
		t.Fatal(err)
	}
	releaseBody, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read .github/workflows/release.yml: %v", err)
	}
	wantLDFlags := fmt.Sprintf("-X %s/internal/cli.version=", module)
	if !strings.Contains(string(releaseBody), wantLDFlags) {
		t.Fatalf(".github/workflows/release.yml must inject version with %q", wantLDFlags)
	}
}

func TestValidateModuleVersionSuffix(t *testing.T) {
	cases := []struct {
		name    string
		module  string
		version string
		wantErr bool
	}{
		{name: "v0 without suffix", module: "example.com/mod", version: "0.9.0", wantErr: false},
		{name: "v1 without suffix", module: "example.com/mod", version: "1.2.3", wantErr: false},
		{name: "v0 with v2 suffix rejected", module: "example.com/mod/v2", version: "0.9.0", wantErr: true},
		{name: "v1 with v2 suffix rejected", module: "example.com/mod/v2", version: "1.2.3", wantErr: true},
		{name: "v2 with v2 suffix", module: "example.com/mod/v2", version: "2.0.0", wantErr: false},
		{name: "v2 missing suffix rejected", module: "example.com/mod", version: "2.0.0", wantErr: true},
		{name: "v5 with v5 suffix", module: "example.com/mod/v5", version: "5.5.0", wantErr: false},
		{name: "v5 missing suffix rejected", module: "example.com/mod", version: "5.5.0", wantErr: true},
		{name: "v5 mismatched v4 suffix rejected", module: "example.com/mod/v4", version: "5.5.0", wantErr: true},
		{name: "invalid semver rejected", module: "example.com/mod/v5", version: "five", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateModuleVersionSuffix(tc.module, tc.version)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for (%q, %q), got nil", tc.module, tc.version)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for (%q, %q): %v", tc.module, tc.version, err)
			}
		})
	}
}
