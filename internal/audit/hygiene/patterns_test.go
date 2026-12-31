package hygiene

import (
	"strings"
	"testing"
)

func TestMatchHygieneGlobAndForbidPatterns(t *testing.T) {
	cases := []struct {
		rel     string
		pattern string
		want    bool
	}{
		{"internal/app/foo_wave_2.go", "*_wave_*", true},
		{"internal/app/foo.go", "*_wave_*", false},
		{"pkg/item_m2_test.go", "*_m[0-9]*", true},
		{"pkg/item_ma_test.go", "*_m[0-9]*", false},
		{"pkg/item_ma_test.go", "*_m[!0-9]*", true},
		{"ui/view_ux.go", "*_ux.go", true},
		{"ui/view_ux.ts", "*_ux.go", false},
		{"a.go", "?.go", true},
		{"ab.go", "?.go", false},
		{"ui/components/button.go", "ui/**/*.go", true},
		{"ui/top.go", "ui/**/*.go", true},
		{"core/components/button.go", "ui/**/*.go", false},
		{"legacy/old.go", "**/legacy/*.go", true},
		{"a/b/legacy/old.go", "**/legacy/*.go", true},
		{"a/b/legacy/sub/old.go", "**/legacy/*.go", false},
		{"dir/sprint_3_view.go", "re:^sprint_[0-9]+_", true},
		{"dir/foo_sprint_3.go", "re:^sprint_[0-9]+_", false},
		{"internal/tmp/scratch.txt", "re:^internal/tmp/", true},
		{"other/internal/tmp/scratch.txt", "re:^internal/tmp/", false},
	}
	for _, tc := range cases {
		got, err := matchForbidPattern(tc.rel, tc.pattern)
		if err != nil {
			t.Fatalf("matchForbidPattern(%q, %q) error: %v", tc.rel, tc.pattern, err)
		}
		if got != tc.want {
			t.Errorf("matchForbidPattern(%q, %q) = %v, want %v", tc.rel, tc.pattern, got, tc.want)
		}
	}
}

func TestForbidFilenamesHardBlocksAllFileTypesAndIsNotRatcheted(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ForbidFilenames = []string{"*_wave_*", "*_ux.*"}
	cfg.Ratchet = map[string]int{"FORBID_NAME|internal": 99, "FORBID_NAME|<root>": 99}

	// Matches both patterns, but emits exactly one finding per file.
	findings := CheckBlob("internal/view_wave_1_ux.go", []byte("package view\n"), BlobContext{Config: cfg})
	if len(findings) != 1 || findings[0].Tag != "FORBID_NAME" || !strings.Contains(findings[0].Detail, "*_wave_*") {
		t.Fatalf("expected single FORBID_NAME for first matching pattern, got %v", findings)
	}

	// Applies to binary files and non-source text files too.
	binFindings := CheckBlob("assets/icon_wave_2.png", []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01}, BlobContext{Config: cfg})
	if len(binFindings) != 1 || binFindings[0].Tag != "FORBID_NAME" {
		t.Fatalf("expected FORBID_NAME on binary file, got %v", binFindings)
	}
	mdFindings := CheckBlob("docs/notes_ux.md", []byte("# notes\n"), BlobContext{Config: cfg})
	if len(mdFindings) != 1 || mdFindings[0].Tag != "FORBID_NAME" {
		t.Fatalf("expected FORBID_NAME on markdown file, got %v", mdFindings)
	}

	// Never absorbed into ratchet baseline buckets.
	if len(CountBaselineBuckets(findings)) != 0 {
		t.Fatalf("FORBID_NAME must not enter baseline buckets")
	}
	kept, suppressed := ApplyBaselineTolerance(findings, cfg.Ratchet)
	if len(kept) != 1 || len(suppressed) != 0 {
		t.Fatalf("FORBID_NAME must not be suppressed by ratchet: kept=%v suppressed=%v", kept, suppressed)
	}

	// Invalid pattern fails closed instead of silently ignoring.
	badCfg := DefaultConfig()
	badCfg.ForbidFilenames = []string{"re:[bad"}
	badFindings := CheckBlob("ok.go", []byte("package ok\n"), BlobContext{Config: badCfg})
	if len(badFindings) != 1 || badFindings[0].Tag != "FORBID_NAME" || !strings.Contains(badFindings[0].Detail, "invalid") {
		t.Fatalf("expected fail-closed FORBID_NAME on invalid pattern, got %v", badFindings)
	}
}

func TestMaxLinesByGlobMergesWithSourceLinePolicy(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{"warn_source_lines":100,"max_source_lines_patterns":{"ui/*.go":250,"ui/exact.go":400}}`))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxLinesByGlob = map[string]int{
		"ui/**/*.go": 180,
		"docs/*.md":  50,
		"*.go":       500,
	}

	// Exact literal path overrides globs.
	if got := sourceLineLimit("ui/exact.go", cfg); got != 400 {
		t.Fatalf("ui/exact.go limit = %d, want 400", got)
	}
	// Strictest matching glob wins across both sources.
	if got := sourceLineLimit("ui/panel.go", cfg); got != 180 {
		t.Fatalf("ui/panel.go limit = %d, want 180", got)
	}
	if got := sourceLineLimit("ui/sub/panel.go", cfg); got != 180 {
		t.Fatalf("ui/sub/panel.go limit = %d, want 180", got)
	}
	if got := sourceLineLimit("cmd/main.go", cfg); got != 500 {
		t.Fatalf("cmd/main.go limit = %d, want 500", got)
	}

	// Non-source text file matching max_lines_by_glob enforces hard BLOAT cap, without source advisory warning.
	mdWarnings := 0
	mdWarnFindings := CheckBlob("docs/spec.md", []byte(strings.Repeat("line\n", 50)), BlobContext{
		Config: cfg, SourceWarning: func(_, _ string) { mdWarnings++ },
	})
	if len(mdWarnFindings) != 0 || mdWarnings != 0 {
		t.Fatalf("non-source at cap must not block or warn: findings=%v warnings=%d", mdWarnFindings, mdWarnings)
	}
	mdBlockFindings := CheckBlob("docs/spec.md", []byte(strings.Repeat("line\n", 51)), BlobContext{
		Config: cfg, SourceWarning: func(_, _ string) { mdWarnings++ },
	})
	if len(mdBlockFindings) != 1 || mdBlockFindings[0].Tag != "BLOAT" || mdWarnings != 0 {
		t.Fatalf("non-source over cap must emit BLOAT without warning: findings=%v warnings=%d", mdBlockFindings, mdWarnings)
	}

	// Source file over cap emits BLOAT without duplicate advisory warning, and honors git:allow-bloat.
	srcWarnings := 0
	srcFindings := CheckBlob("ui/panel.go", []byte(strings.Repeat("// line\n", 181)), BlobContext{
		Config: cfg, SourceWarning: func(_, _ string) { srcWarnings++ },
	})
	if len(srcFindings) != 1 || srcFindings[0].Tag != "BLOAT" || srcWarnings != 0 {
		t.Fatalf("source over cap must emit BLOAT without advisory: findings=%v warnings=%d", srcFindings, srcWarnings)
	}
	pragmaFindings := CheckBlob("ui/panel.go", []byte("// git:allow-bloat\n"+strings.Repeat("// line\n", 181)), BlobContext{
		Config: cfg, SourceWarning: func(_, _ string) { srcWarnings++ },
	})
	if len(pragmaFindings) != 0 {
		t.Fatalf("expected git:allow-bloat to suppress BLOAT, got %v", pragmaFindings)
	}
}
