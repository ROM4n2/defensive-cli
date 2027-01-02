package storage

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSaveLoadRoundTripExactWireFormat(t *testing.T) {
	dir := t.TempDir()
	path := StatePath(dir)
	record := Record{
		TreeHash: "abc123", Target: "tests/目录.py", VerifiedAt: "2026-12-21T01:02:03+00:00",
		FailCount: 2, AcceptanceKey: "key&value",
	}
	if err := Save(path, record); err != nil {
		t.Fatalf("save: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n" +
		"  \"schema_version\": \"1\",\n" +
		"  \"tree_hash\": \"abc123\",\n" +
		"  \"target\": \"tests/目录.py\",\n" +
		"  \"verified_at\": \"2026-12-21T01:02:03+00:00\",\n" +
		"  \"fail_count\": 2,\n" +
		"  \"acceptance_key\": \"key&value\"\n" +
		"}\n"
	if string(body) != want {
		t.Fatalf("wire format mismatch:\n got: %q\nwant: %q", string(body), want)
	}
	loaded := Load(path)
	if !reflect.DeepEqual(loaded, record) {
		t.Fatalf("round trip mismatch: got %+v want %+v", loaded, record)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != StateFileName {
		t.Fatalf("unexpected files left behind: %v", entries)
	}
}

func TestLoadCorruptAndHistoricalStates(t *testing.T) {
	dir := t.TempDir()
	if got := Load(filepath.Join(dir, "missing.json")); !reflect.DeepEqual(got, Record{}) {
		t.Fatalf("missing file should read as zero record: %+v", got)
	}
	cases := []struct {
		name string
		body string
		want Record
	}{
		{"corrupt", "{not json", Record{}},
		{"array", "[1, 2]", Record{}},
		{"null", "null", Record{}},
		{"historical-minimal", `{"tree_hash":"t","target":"all","verified_at":"2020-01-01T00:00:00+00:00"}`, Record{TreeHash: "t", Target: "all", VerifiedAt: "2020-01-01T00:00:00+00:00"}},
		{"unknown-fields-ignored", `{"tree_hash":"t","extra":true,"schema_version":"99"}`, Record{TreeHash: "t"}},
		{"negative-fail-count", `{"tree_hash":"t","fail_count":-5}`, Record{TreeHash: "t"}},
		{"float-fail-count", `{"fail_count":2.5}`, Record{}},
		{"string-fail-count", `{"fail_count":"2"}`, Record{}},
		{"bool-fail-count", `{"fail_count":true}`, Record{FailCount: 1}},
		{"coerced-string", `{"tree_hash":123,"target":false}`, Record{TreeHash: "123"}},
	}
	for _, item := range cases {
		path := filepath.Join(dir, item.name+".json")
		if err := os.WriteFile(path, []byte(item.body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := Load(path); !reflect.DeepEqual(got, item.want) {
			t.Errorf("%s: got %+v want %+v", item.name, got, item.want)
		}
	}
}

func TestSaveReplacesCorruptFileAndCreatesParent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", StateFileName)
	if err := Save(path, Record{Target: "all"}); err != nil {
		t.Fatalf("save should create parent: %v", err)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Record{TreeHash: strings.Repeat("b", 40), Target: "all"}); err != nil {
		t.Fatalf("save over corrupt file: %v", err)
	}
	loaded := Load(path)
	if loaded.TreeHash != strings.Repeat("b", 40) || loaded.Target != "all" {
		t.Fatalf("unexpected loaded record: %+v", loaded)
	}
}

func TestSaveLoadProvenanceRoundTripAndMalformedSummary(t *testing.T) {
	dir := t.TempDir()
	path := StatePath(dir)
	tree := strings.Repeat("a", 40)
	base := strings.Repeat("b", 40)
	record := Record{
		TreeHash:     tree,
		Target:       "impact:3/21",
		VerifiedAt:   "2026-12-24T12:00:00+00:00",
		Source:       "mixed",
		Runner:       "go",
		Command:      []string{"go", "test", "./..."},
		BaselineTree: base,
		ImpactSummary: &ImpactSummary{
			Ran:      3,
			Reused:   18,
			Total:    21,
			Units:    []string{"internal/config", "internal/receipt", "tests/e2e"},
			Triggers: []string{"e2e-cli"},
		},
	}
	if err := Save(path, record); err != nil {
		t.Fatalf("save provenance: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, want := range []string{`"schema_version": "1"`, `"source": "mixed"`, `"runner": "go"`, `"command": [`, `"baseline_tree": "` + base + `"`, `"impact_summary"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("wire format missing %s:\n%s", want, text)
		}
	}
	loaded, err := ReadState(path)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if !reflect.DeepEqual(loaded, record) {
		t.Fatalf("provenance round trip mismatch:\n got: %+v\nwant: %+v", loaded, record)
	}

	legacy := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacy, []byte(`{"schema_version":"1","tree_hash":"`+tree+`","target":"all","verified_at":"2026-12-20T00:00:00+00:00","fail_count":0,"acceptance_key":""}`), 0o644); err != nil {
		t.Fatal(err)
	}
	gotLegacy := Load(legacy)
	if gotLegacy.Source != "" || gotLegacy.BaselineTree != "" || gotLegacy.ImpactSummary != nil {
		t.Fatalf("legacy record must have empty provenance: %+v", gotLegacy)
	}

	for name, raw := range map[string]string{
		"negative":   `{"tree_hash":"t","impact_summary":{"ran":-1,"reused":0,"total":5}}`,
		"non-object": `{"tree_hash":"t","impact_summary":"bad"}`,
		"bad-units":  `{"tree_hash":"t","impact_summary":{"ran":1,"reused":0,"total":2,"units":[123]}}`,
		"float-ran":  `{"tree_hash":"t","impact_summary":{"ran":1.5,"reused":0,"total":2}}`,
	} {
		badPath := filepath.Join(dir, name+".json")
		if err := os.WriteFile(badPath, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		got := Load(badPath)
		if got.TreeHash != "t" || got.ImpactSummary != nil {
			t.Errorf("%s: malformed summary should decode as nil: %+v", name, got)
		}
	}
}

func TestSaveLoadSkippedModulesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := StatePath(dir)
	record := Record{
		TreeHash:   strings.Repeat("c", 40),
		Target:     "all",
		VerifiedAt: "2027-01-02T12:00:00+00:00",
		Source:     "executed",
		Runner:     "go",
		Command:    []string{"go", "test", "./..."},
		SkippedModules: []SkippedModule{
			{Path: "desktop-native", Reason: "Windows-only native UI; requires windows (host=linux/amd64)"},
		},
	}
	if err := Save(path, record); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded := Load(path)
	if !reflect.DeepEqual(loaded.SkippedModules, record.SkippedModules) {
		t.Fatalf("skipped_modules = %+v, want %+v", loaded.SkippedModules, record.SkippedModules)
	}
	for name, raw := range map[string]string{
		"non-array":    `{"tree_hash":"t","skipped_modules":"bad"}`,
		"missing-path": `{"tree_hash":"t","skipped_modules":[{"reason":"r"}]}`,
		"bad-reason":   `{"tree_hash":"t","skipped_modules":[{"path":"m","reason":123}]}`,
	} {
		badPath := filepath.Join(dir, "skip-"+name+".json")
		if err := os.WriteFile(badPath, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := Load(badPath); got.SkippedModules != nil {
			t.Errorf("%s: expected nil skipped_modules, got %+v", name, got.SkippedModules)
		}
	}
}
