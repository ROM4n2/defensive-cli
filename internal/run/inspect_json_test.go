package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestInspectStatsJSONStatusesAndBrokenConfig(t *testing.T) {
	runTestParallel(t)
	repo := initStatsRepo(t)
	gd := filepath.Join(repo, ".git")
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests\nbroken"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Absent stats -> status="absent", non-null empty fallbacks/recent, null rates.
	absentRes := InspectStatsJSON(Options{ExplicitCwd: repo})
	if absentRes.ExitCode != 0 {
		t.Fatalf("absent failed: %+v", absentRes)
	}
	var absent struct {
		SchemaVersion int                     `json:"schema_version"`
		ReadOnly      bool                    `json:"read_only"`
		Status        string                  `json:"status"`
		StatsSchema   int                     `json:"stats_schema"`
		MaxRecent     int                     `json:"max_recent"`
		Rates         map[string]*float64     `json:"rates"`
		Fallbacks     map[string]int          `json:"fallbacks"`
		Recent        []storage.RunStatsEntry `json:"recent"`
	}
	if err := json.Unmarshal([]byte(absentRes.JSON), &absent); err != nil {
		t.Fatalf("invalid absent JSON: %v\n%s", err, absentRes.JSON)
	}
	if absent.SchemaVersion != 1 || !absent.ReadOnly || absent.Status != "absent" || absent.StatsSchema != storage.RunStatsSchema || absent.MaxRecent != storage.RunStatsMaxRecent {
		t.Fatalf("unexpected absent payload: %+v", absent)
	}
	if absent.Fallbacks == nil || absent.Recent == nil {
		t.Fatalf("fallbacks and recent must be non-null empty containers: %s", absentRes.JSON)
	}
	if absent.Rates["reuse"] != nil || absent.Rates["impact"] != nil || absent.Rates["unit_reuse"] != nil {
		t.Fatalf("expected null rates on absent stats: %+v", absent.Rates)
	}

	// Populated stats.
	if err := storage.RecordRunStats(storage.RunStatsPath(gd), storage.RunStatsEntry{
		TS: "2026-12-30T01:02:03Z", Strategy: storage.RunStrategyImpactMixed, Outcome: storage.RunOutcomePassed,
		Runner: "go", DurationMS: 250, PhaseMS: storage.RunPhaseMS{GitHash: 10, Probe: 20, Select: 5, Exec: 215},
		Planned: 4, Executed: 2, Reused: 2, TotalTestable: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.RecordRunStats(storage.RunStatsPath(gd), storage.RunStatsEntry{
		TS: "2026-12-30T01:03:00Z", Strategy: storage.RunStrategyFullReused, Outcome: storage.RunOutcomePassed,
		Runner: "go", DurationMS: 100, PhaseMS: storage.RunPhaseMS{GitHash: 10, Probe: 15, Select: 0, Exec: 0},
		Planned: 10, Executed: 0, Reused: 10, TotalTestable: 10, FallbackCategory: storage.FallbackSharedPath,
	}); err != nil {
		t.Fatal(err)
	}
	statsPath := storage.RunStatsPath(gd)
	before, err := os.ReadFile(statsPath)
	if err != nil {
		t.Fatal(err)
	}
	okRes := InspectStatsJSON(Options{ExplicitCwd: repo})
	if okRes.ExitCode != 0 {
		t.Fatalf("ok failed: %+v", okRes)
	}
	var okPayload inspectStatsJSONPayload
	if err := json.Unmarshal([]byte(okRes.JSON), &okPayload); err != nil {
		t.Fatalf("invalid ok JSON: %v\n%s", err, okRes.JSON)
	}
	if okPayload.Status != "ok" || okPayload.Totals.Runs != 2 || okPayload.Totals.Passed != 2 {
		t.Fatalf("unexpected totals: %+v", okPayload)
	}
	if okPayload.Rates.Reuse == nil || *okPayload.Rates.Reuse != 0.5 {
		t.Fatalf("want reuse rate 0.5, got %v", okPayload.Rates.Reuse)
	}
	if okPayload.Rates.Impact == nil || *okPayload.Rates.Impact != 0.5 {
		t.Fatalf("want impact rate 0.5, got %v", okPayload.Rates.Impact)
	}
	if okPayload.Fallbacks[storage.FallbackSharedPath] != 1 || len(okPayload.Recent) != 2 {
		t.Fatalf("unexpected fallbacks/recent: %+v", okPayload)
	}
	if after, readErr := os.ReadFile(statsPath); readErr != nil || string(after) != string(before) {
		t.Fatalf("InspectStatsJSON mutated stats file: %v", readErr)
	}

	// Corrupt stats -> status="corrupt", read-only.
	corruptBody := "{corrupt-json"
	if err := os.WriteFile(statsPath, []byte(corruptBody), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptRes := InspectStatsJSON(Options{ExplicitCwd: repo})
	if corruptRes.ExitCode != 0 {
		t.Fatalf("corrupt failed: %+v", corruptRes)
	}
	var corruptPayload inspectStatsJSONPayload
	if err := json.Unmarshal([]byte(corruptRes.JSON), &corruptPayload); err != nil {
		t.Fatalf("invalid corrupt JSON: %v\n%s", err, corruptRes.JSON)
	}
	if corruptPayload.Status != "corrupt" || corruptPayload.Fallbacks == nil || corruptPayload.Recent == nil {
		t.Fatalf("unexpected corrupt payload: %+v", corruptPayload)
	}
	if still, _ := os.ReadFile(statsPath); string(still) != corruptBody {
		t.Fatal("InspectStatsJSON mutated corrupt stats file")
	}
}

func TestInspectEventsJSONEmptyPopulatedAndBrokenConfig(t *testing.T) {
	runTestParallel(t)
	repo := initStatsRepo(t)
	gd := filepath.Join(repo, ".git")
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[future]\nunknown = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	emptyRes := InspectEventsJSON(Options{ExplicitCwd: repo})
	if emptyRes.ExitCode != 0 {
		t.Fatalf("empty events failed: %+v", emptyRes)
	}
	if !strings.Contains(emptyRes.JSON, `"events": []`) {
		t.Fatalf("expected non-null empty events array:\n%s", emptyRes.JSON)
	}

	if err := storage.AppendCLIEvent(storage.CLIEventsPath(gd), storage.CLIEvent{
		Timestamp: "2026-12-30T01:00:00Z",
		Severity:  storage.CLIEventSeverityWarn,
		Kind:      storage.CLIEventConfigVersionMismatch,
		Command:   "run",
		Version:   "5.4.0",
		Detail:    "unknown section [future]",
	}); err != nil {
		t.Fatal(err)
	}
	res := InspectEventsJSON(Options{ExplicitCwd: repo})
	if res.ExitCode != 0 {
		t.Fatalf("events failed: %+v", res)
	}
	var payload inspectEventsJSONPayload
	if err := json.Unmarshal([]byte(res.JSON), &payload); err != nil {
		t.Fatalf("invalid events JSON: %v\n%s", err, res.JSON)
	}
	if payload.SchemaVersion != 1 || !payload.ReadOnly || payload.MaxEntries != storage.CLIEventsMaxEntries || payload.Count != 1 || len(payload.Events) != 1 {
		t.Fatalf("unexpected events payload: %+v", payload)
	}
	if payload.Events[0].Kind != storage.CLIEventConfigVersionMismatch || payload.Events[0].Detail != "unknown section [future]" {
		t.Fatalf("unexpected event entry: %+v", payload.Events[0])
	}
}
