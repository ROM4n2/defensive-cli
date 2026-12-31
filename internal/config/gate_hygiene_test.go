package config

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestGateHygieneValidConfigs(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/hygiene\n")
	writeFile(t, filepath.Join(root, ConfigFileName), `
[gate.hygiene]
forbid_filenames = ["*_wave_*", "*_m[0-9]*", "*_ux.go", "ui/**/*.tmp", "re:^sprint_[0-9]+_"]

[gate.hygiene.max_lines_by_glob]
"ui/**/*.tsx" = 250
"cmd/*.go" = 120
"web/exact.ts" = 400
`)
	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantForbid := []string{"*_wave_*", "*_m[0-9]*", "*_ux.go", "ui/**/*.tmp", "re:^sprint_[0-9]+_"}
	if !slices.Equal(cfg.GateHygiene.ForbidFilenames, wantForbid) {
		t.Fatalf("ForbidFilenames = %v, want %v", cfg.GateHygiene.ForbidFilenames, wantForbid)
	}
	if cfg.GateHygiene.MaxLinesByGlob["ui/**/*.tsx"] != 250 ||
		cfg.GateHygiene.MaxLinesByGlob["cmd/*.go"] != 120 ||
		cfg.GateHygiene.MaxLinesByGlob["web/exact.ts"] != 400 {
		t.Fatalf("unexpected MaxLinesByGlob: %v", cfg.GateHygiene.MaxLinesByGlob)
	}

	// Inline table form also parses cleanly.
	writeFile(t, filepath.Join(root, ConfigFileName), `
[gate]
hygiene = { forbid_filenames = ["tmp_*"], max_lines_by_glob = { "*.go" = 300 } }
`)
	cfg, err = Load(root)
	if err != nil {
		t.Fatalf("inline table failed: %v", err)
	}
	if !slices.Equal(cfg.GateHygiene.ForbidFilenames, []string{"tmp_*"}) || cfg.GateHygiene.MaxLinesByGlob["*.go"] != 300 {
		t.Fatalf("unexpected inline config: %+v", cfg.GateHygiene)
	}
}

func TestGateHygieneUnknownKeyFlagsVersionMismatch(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/hygiene\n")
	writeFile(t, filepath.Join(root, ConfigFileName), `
[gate.hygiene]
unknown_rule = true
`)
	_, err := Load(root)
	var cfgErr *ConfigError
	if !errors.As(err, &cfgErr) || !cfgErr.UnknownKey {
		t.Fatalf("expected ConfigError with UnknownKey=true, got %v", err)
	}
}

func TestGateHygieneRejectsInvalidConfigs(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"hygiene not table", "[gate]\nhygiene = true\n"},
		{"forbid not array", "[gate.hygiene]\nforbid_filenames = \"*_wave_*\"\n"},
		{"forbid non-string element", "[gate.hygiene]\nforbid_filenames = [123]\n"},
		{"forbid empty pattern", "[gate.hygiene]\nforbid_filenames = [\"\"]\n"},
		{"forbid whitespace padded", "[gate.hygiene]\nforbid_filenames = [\" *.go \"]\n"},
		{"forbid control char", "[gate.hygiene]\nforbid_filenames = [\"bad\\tname.go\"]\n"},
		{"forbid empty regex", "[gate.hygiene]\nforbid_filenames = [\"re:\"]\n"},
		{"forbid invalid regex", "[gate.hygiene]\nforbid_filenames = [\"re:[unclosed\"]\n"},
		{"forbid backslash", "[gate.hygiene]\nforbid_filenames = [\"a\\\\b.go\"]\n"},
		{"forbid absolute path", "[gate.hygiene]\nforbid_filenames = [\"/a/b.go\"]\n"},
		{"forbid drive path", "[gate.hygiene]\nforbid_filenames = [\"C:/a/b.go\"]\n"},
		{"forbid parent traversal", "[gate.hygiene]\nforbid_filenames = [\"../a.go\"]\n"},
		{"forbid dot segment", "[gate.hygiene]\nforbid_filenames = [\"./a.go\"]\n"},
		{"forbid empty segment", "[gate.hygiene]\nforbid_filenames = [\"a//b.go\"]\n"},
		{"forbid unclosed char class", "[gate.hygiene]\nforbid_filenames = [\"a[0-9.go\"]\n"},
		{"forbid empty char class", "[gate.hygiene]\nforbid_filenames = [\"a[].go\"]\n"},
		{"forbid slash in char class", "[gate.hygiene]\nforbid_filenames = [\"a[b/c].go\"]\n"},
		{"max_lines not table", "[gate.hygiene]\nmax_lines_by_glob = [\"*.go\"]\n"},
		{"max_lines re prefix rejected", "[gate.hygiene.max_lines_by_glob]\n\"re:.*\\\\.go$\" = 100\n"},
		{"max_lines zero", "[gate.hygiene.max_lines_by_glob]\n\"*.go\" = 0\n"},
		{"max_lines negative", "[gate.hygiene.max_lines_by_glob]\n\"*.go\" = -5\n"},
		{"max_lines float", "[gate.hygiene.max_lines_by_glob]\n\"*.go\" = 12.5\n"},
		{"max_lines bool", "[gate.hygiene.max_lines_by_glob]\n\"*.go\" = true\n"},
		{"max_lines string", "[gate.hygiene.max_lines_by_glob]\n\"*.go\" = \"100\"\n"},
		{"max_lines invalid glob", "[gate.hygiene.max_lines_by_glob]\n\"../x.go\" = 100\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "go.mod"), "module example.com/hygiene\n")
			writeFile(t, filepath.Join(root, ConfigFileName), tc.body)
			if _, err := Load(root); err == nil {
				t.Fatalf("expected error for %s:\n%s", tc.name, tc.body)
			}
		})
	}
}
