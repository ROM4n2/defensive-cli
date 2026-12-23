package storage

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestProgressRoundTripExactWireFormatAndClear(t *testing.T) {
	dir := t.TempDir()
	path := ProgressPath(dir)
	if filepath.Base(path) != "dfs-run-progress.json" || filepath.Dir(path) != dir {
		t.Fatalf("unexpected progress path: %s", path)
	}
	record := ProgressRecord{
		SchemaVersion: "1", TreeHash: "tree-1",
		Command: []string{"go", "test", "./..."}, Completed: []string{"pkg/a", "pkg/b", "pkg/a"},
	}
	if err := SaveProgress(path, record); err != nil {
		t.Fatalf("save progress: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n" +
		"  \"schema_version\": \"1\",\n" +
		"  \"tree_hash\": \"tree-1\",\n" +
		"  \"command\": [\n" +
		"    \"go\",\n" +
		"    \"test\",\n" +
		"    \"./...\"\n" +
		"  ],\n" +
		"  \"completed\": [\n" +
		"    \"pkg/a\",\n" +
		"    \"pkg/b\"\n" +
		"  ]\n" +
		"}\n"
	if string(body) != want {
		t.Fatalf("wire mismatch:\n got: %q\nwant: %q", string(body), want)
	}
	loaded, ok := LoadProgress(path)
	if !ok {
		t.Fatal("saved progress must load")
	}
	record.Completed = []string{"pkg/a", "pkg/b"}
	if !reflect.DeepEqual(loaded, record) {
		t.Fatalf("roundtrip = %+v want %+v", loaded, record)
	}
	if err := ClearProgress(path); err != nil {
		t.Fatalf("clear progress: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("progress must be removed: %v", err)
	}
	if err := ClearProgress(path); err != nil {
		t.Fatalf("clearing missing progress must be a no-op: %v", err)
	}
}

func TestProgressEvidenceWireFormatAndFiltering(t *testing.T) {
	dir := t.TempDir()
	path := ProgressPath(dir)
	record := ProgressRecord{
		SchemaVersion: "1", TreeHash: "tree-1", Command: []string{"go", "test", "./..."},
		Completed: []string{"pkg/a", "pkg/b", "pkg/a"},
		Evidence:  map[string]int{"pkg/a": 2, "pkg/b": 0, "pkg/c": 3},
	}
	if err := SaveProgress(path, record); err != nil {
		t.Fatalf("save progress: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n" +
		"  \"schema_version\": \"1\",\n" +
		"  \"tree_hash\": \"tree-1\",\n" +
		"  \"command\": [\n" +
		"    \"go\",\n" +
		"    \"test\",\n" +
		"    \"./...\"\n" +
		"  ],\n" +
		"  \"completed\": [\n" +
		"    \"pkg/a\",\n" +
		"    \"pkg/b\"\n" +
		"  ],\n" +
		"  \"evidence\": {\n" +
		"    \"pkg/a\": 2\n" +
		"  }\n" +
		"}\n"
	if string(body) != want {
		t.Fatalf("wire mismatch:\n got: %q\nwant: %q", string(body), want)
	}
	loaded, ok := LoadProgress(path)
	if !ok || !reflect.DeepEqual(loaded.Completed, []string{"pkg/a", "pkg/b"}) ||
		!reflect.DeepEqual(loaded.Evidence, map[string]int{"pkg/a": 2}) {
		t.Fatalf("loaded = %+v ok=%v", loaded, ok)
	}
}

func TestSaveProgressOmitsInvalidEvidence(t *testing.T) {
	path := ProgressPath(t.TempDir())
	record := ProgressRecord{
		SchemaVersion: "1", TreeHash: "tree-1", Command: []string{"go", "test", "./..."},
		Completed: []string{"pkg/a"}, Evidence: map[string]int{"pkg/a": 0, "pkg/b": 2},
	}
	if err := SaveProgress(path, record); err != nil {
		t.Fatalf("save progress: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "\"evidence\"") {
		t.Fatalf("invalid evidence must be omitted: %s", body)
	}
}

func TestLoadProgressFiltersInvalidEvidence(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name     string
		body     string
		evidence map[string]int
	}{
		{"valid", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"],"evidence":{"a":2}}`, map[string]int{"a": 2}},
		{"missing", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"]}`, nil},
		{"mixed", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a","b"],"evidence":{"a":3,"b":0,"c":4}}`, map[string]int{"a": 3}},
		{"zero", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"],"evidence":{"a":0}}`, nil},
		{"negative", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"],"evidence":{"a":-1}}`, nil},
		{"string-value", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"],"evidence":{"a":"1"}}`, nil},
		{"fraction", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"],"evidence":{"a":1.5}}`, nil},
		{"boolean", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"],"evidence":{"a":true}}`, nil},
		{"not-completed", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"],"evidence":{"b":1}}`, nil},
		{"array-field", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"],"evidence":[]}`, nil},
		{"string-field", `{"schema_version":"1","tree_hash":"t","command":["go"],"completed":["a"],"evidence":"bad"}`, nil},
	}
	for _, item := range cases {
		path := filepath.Join(dir, item.name+".json")
		if err := os.WriteFile(path, []byte(item.body), 0o644); err != nil {
			t.Fatal(err)
		}
		record, ok := LoadProgress(path)
		if !ok {
			t.Errorf("%s: record must stay readable", item.name)
			continue
		}
		if !reflect.DeepEqual(record.Evidence, item.evidence) {
			t.Errorf("%s: evidence = %v want %v", item.name, record.Evidence, item.evidence)
		}
	}
}

func TestLoadProgressIgnoresCorruptAndInvalidShapes(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"missing":    "",
		"corrupt":    "{broken",
		"array":      "[1, 2]",
		"null":       "null",
		"wrong-type": `{"schema_version": "1", "tree_hash": "t", "command": ["go"], "completed": [1]}`,
	}
	for name, body := range cases {
		path := filepath.Join(dir, name+".json")
		if name != "missing" {
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if record, ok := LoadProgress(path); ok || record.TreeHash != "" || len(record.Completed) != 0 {
			t.Errorf("%s: got %+v ok=%v, want invalid", name, record, ok)
		}
	}
}

func TestLastPassRoundTripExactWireFormatAndDiscard(t *testing.T) {
	dir := t.TempDir()
	path := LastPassPath(dir)
	if filepath.Base(path) != "dfs-run-last-pass.json" || filepath.Dir(path) != dir {
		t.Fatalf("unexpected last-pass path: %s", path)
	}
	record := LastPassRecord{
		Schema: 1, Tree: "tree-1", Fingerprint: "fp-1", VerifiedAt: "2026-12-21T01:02:03+00:00",
	}
	if err := SaveLastPass(path, record); err != nil {
		t.Fatalf("save last-pass: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n" +
		"  \"schema\": 1,\n" +
		"  \"tree\": \"tree-1\",\n" +
		"  \"fingerprint\": \"fp-1\",\n" +
		"  \"verified_at\": \"2026-12-21T01:02:03+00:00\"\n" +
		"}\n"
	if string(body) != want {
		t.Fatalf("wire mismatch:\n got: %q\nwant: %q", string(body), want)
	}
	loaded, ok := LoadLastPass(path)
	if !ok || loaded != record {
		t.Fatalf("roundtrip = %+v ok=%v want %+v", loaded, ok, record)
	}
	if !DiscardLastPass(path) {
		t.Fatal("discard existing cache must succeed")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cache still exists: %v", err)
	}
	if !DiscardLastPass(path) {
		t.Fatal("discard missing cache must succeed")
	}
}

func TestLoadLastPassRejectsCorruptOversizedAndInvalidShapes(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"missing":        "",
		"corrupt":        "{broken",
		"array":          "[1, 2]",
		"null":           "null",
		"wrong-schema":   `{"schema": "1", "tree": "t", "fingerprint": "fp", "verified_at": "x"}`,
		"wrong-verified": `{"schema": 1, "tree": "t", "fingerprint": "fp", "verified_at": 3}`,
		"oversized":      `{"schema": 1, "tree": "t", "fingerprint": "` + strings.Repeat("a", 5000) + `"}`,
	}
	for name, body := range cases {
		path := filepath.Join(dir, name+".json")
		if name != "missing" {
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if record, ok := LoadLastPass(path); ok || record != (LastPassRecord{}) {
			t.Errorf("%s: got %+v ok=%v, want invalid", name, record, ok)
		}
	}
}

func TestReadProgressPreservesConcreteErrors(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.json")
	if _, err := ReadProgress(missing); !os.IsNotExist(err) {
		t.Fatalf("missing progress error = %v, want not exist", err)
	}
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadProgress(corrupt); err == nil || !strings.Contains(err.Error(), "invalid progress JSON") {
		t.Fatalf("corrupt progress error = %v", err)
	}
	if _, ok := LoadProgress(corrupt); ok {
		t.Fatalf("LoadProgress must keep rejecting corrupt progress")
	}
	shape := filepath.Join(dir, "shape.json")
	if err := os.WriteFile(shape, []byte("[1,2]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadProgress(shape); err == nil || !strings.Contains(err.Error(), "invalid progress record shape") {
		t.Fatalf("shape progress error = %v", err)
	}
}
