package hygiene

import (
	"strings"
	"testing"
)

func TestSourceLinePolicyBoundaries(t *testing.T) {
	for _, tc := range []struct {
		n              int
		warning, block bool
	}{
		{499, false, false}, {500, false, false}, {501, true, false}, {1000, true, false}, {1001, false, true},
	} {
		warnings := 0
		findings := CheckBlob("a.go", []byte(strings.Repeat("// line\n", tc.n)), BlobContext{
			Config: DefaultConfig(), SourceWarning: func(_, _ string) { warnings++ },
		})
		if (warnings == 1) != tc.warning || (len(findings) == 1 && findings[0].Tag == "BLOAT") != tc.block {
			t.Errorf("%d lines: warnings=%d findings=%v", tc.n, warnings, findings)
		}
		if tc.warning && len(CountBaselineBuckets(findings)) != 0 {
			t.Fatal("advisory polluted baseline")
		}
	}
}

func TestSourceLinePolicyOverrides(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{"warn_source_lines":300,"max_source_lines_patterns":{"*.d.ts":2000,"web/*.d.ts":700,"web/types.d.ts":1500,"scripts/*.go":100}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		rel   string
		limit int
	}{
		{"other/types.d.ts", 2000}, {"web/model.d.ts", 700}, {"web/types.d.ts", 1500},
		{"scripts/foo.go", 100}, {"app.go", 1000},
	} {
		if got := sourceLineLimit(tc.rel, cfg); got != tc.limit {
			t.Errorf("%s: limit=%d want %d", tc.rel, got, tc.limit)
		}
	}
	warnings := 0
	ctx := BlobContext{Config: cfg, SourceWarning: func(_, _ string) { warnings++ }}
	for _, rel := range []string{"web/model.d.ts", "text.md", "binary.go"} {
		blob := []byte(strings.Repeat("// line\n", 301))
		if rel == "binary.go" {
			blob[0] = 0
		}
		CheckBlob(rel, blob, ctx)
	}
	if warnings != 1 {
		t.Fatalf("expected one source advisory, got %d", warnings)
	}
}

func TestSourceLinePolicyRejectsInvalidConfig(t *testing.T) {
	for _, json := range []string{
		`{"warn_source_lines":0}`, `{"warn_source_lines":-1}`, `{"warn_source_lines":1.5}`,
		`{"warn_source_lines":true}`, `{"warn_source_lines":"500"}`, `{"warn_source_lines":null}`,
		`{"max_source_lines_patterns":null}`, `{"max_source_lines_patterns":[]}`,
		`{"max_source_lines_patterns":{"*.ts":0}}`, `{"max_source_lines_patterns":{"*.ts":-1}}`,
		`{"max_source_lines_patterns":{"*.ts":1.5}}`, `{"max_source_lines_patterns":{"*.ts":"2000"}}`,
		`{"max_source_lines_patterns":{"*.ts":true}}`, `{"max_source_lines_patterns":{"*.ts":null}}`,
		`{"max_source_lines_patterns":{"":1000}}`, `{"max_source_lines_patterns":{"../x.go":1000}}`,
		`{"max_source_lines_patterns":{"[.go":1000}}`, `{"max_source_lines_patterns":{"*.ts":999999999999999999999999}}`,
	} {
		if _, err := ParseConfig([]byte(json)); err == nil {
			t.Errorf("accepted invalid config: %s", json)
		}
	}
}
