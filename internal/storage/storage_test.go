package storage

import (
	"os"
	"path/filepath"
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
	if loaded != record {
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
	if got := Load(filepath.Join(dir, "missing.json")); got != (Record{}) {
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
		if got := Load(path); got != item.want {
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
