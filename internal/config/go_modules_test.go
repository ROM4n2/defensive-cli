package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func loadConfigTOML(t *testing.T, content string) (Config, error) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ConfigFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write .dfs.toml: %v", err)
	}
	return Load(root)
}

func TestDecodeGoModulesValid(t *testing.T) {
	cfg, err := loadConfigTOML(t, `
[tests]
command = ["go", "test", "./..."]

[[tests.go_modules]]
path = "."
platforms = ["linux", "darwin/arm64", "linux"]

[[tests.go_modules]]
path = "desktop-native"
platforms = ["windows", "windows/amd64"]
reason = "Windows-only native UI"
`)
	if err != nil {
		t.Fatalf("Load unexpected error: %v", err)
	}
	want := []GoModuleRule{
		{Path: ".", Platforms: []string{"linux", "darwin/arm64"}},
		{Path: "desktop-native", Platforms: []string{"windows", "windows/amd64"}, Reason: "Windows-only native UI"},
	}
	if !reflect.DeepEqual(cfg.GoModules, want) {
		t.Fatalf("GoModules = %+v, want %+v", cfg.GoModules, want)
	}
}

func TestDecodeGoModulesRejectsInvalid(t *testing.T) {
	longReason := strings.Repeat("a", maxGoModuleReasonRunes+1)
	cases := []struct {
		name string
		toml string
		want string
	}{
		{
			name: "not array of tables",
			toml: "[tests]\ngo_modules = \"desktop\"\n",
			want: "array of tables",
		},
		{
			name: "unknown key",
			toml: "[[tests.go_modules]]\npath = \"mod\"\nplatforms = [\"linux\"]\nextra = true\n",
			want: "unknown key",
		},
		{
			name: "missing path",
			toml: "[[tests.go_modules]]\nplatforms = [\"linux\"]\n",
			want: "path must be a non-empty string",
		},
		{
			name: "backslash path",
			toml: "[[tests.go_modules]]\npath = \"a\\\\b\"\nplatforms = [\"linux\"]\n",
			want: "forward slashes",
		},
		{
			name: "absolute posix path",
			toml: "[[tests.go_modules]]\npath = \"/abs\"\nplatforms = [\"linux\"]\n",
			want: "relative path",
		},
		{
			name: "drive path",
			toml: "[[tests.go_modules]]\npath = \"C:/abs\"\nplatforms = [\"windows\"]\n",
			want: "relative path",
		},
		{
			name: "glob path",
			toml: "[[tests.go_modules]]\npath = \"desktop-*\"\nplatforms = [\"windows\"]\n",
			want: "glob characters",
		},
		{
			name: "dot prefix path",
			toml: "[[tests.go_modules]]\npath = \"./desktop\"\nplatforms = [\"windows\"]\n",
			want: "normalized relative path",
		},
		{
			name: "trailing slash path",
			toml: "[[tests.go_modules]]\npath = \"desktop/\"\nplatforms = [\"windows\"]\n",
			want: "normalized relative path",
		},
		{
			name: "parent traversal path",
			toml: "[[tests.go_modules]]\npath = \"../outside\"\nplatforms = [\"windows\"]\n",
			want: "inside the repository root",
		},
		{
			name: "duplicate path",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"windows\"]\n[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"linux\"]\n",
			want: "duplicate module path",
		},
		{
			name: "missing platforms",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\n",
			want: "at least one platform",
		},
		{
			name: "empty platforms",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = []\n",
			want: "at least one platform",
		},
		{
			name: "invalid goos win32",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"win32\"]\n",
			want: "invalid GOOS",
		},
		{
			name: "invalid goos macos",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"macos\"]\n",
			want: "invalid GOOS",
		},
		{
			name: "uppercase goos",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"Windows\"]\n",
			want: "invalid GOOS",
		},
		{
			name: "invalid goarch",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"linux/x64\"]\n",
			want: "invalid GOOS/GOARCH",
		},
		{
			name: "extra slash in platform",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"linux/amd64/v1\"]\n",
			want: "invalid GOOS/GOARCH",
		},
		{
			name: "reason not string",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"windows\"]\nreason = 123\n",
			want: "reason must be a string",
		},
		{
			name: "reason control char",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"windows\"]\nreason = \"bad\\nreason\"\n",
			want: "control characters",
		},
		{
			name: "reason too long",
			toml: "[[tests.go_modules]]\npath = \"desktop\"\nplatforms = [\"windows\"]\nreason = \"" + longReason + "\"\n",
			want: "at most 160 characters",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadConfigTOML(t, tc.toml)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}
