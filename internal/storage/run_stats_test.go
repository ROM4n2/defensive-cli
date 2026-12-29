package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunStatsCountersRingAndByteCap(t *testing.T) {
	dir := t.TempDir()
	path := RunStatsPath(dir)

	if RunStatsMaxBytes != 64*1024 {
		t.Fatalf("RunStatsMaxBytes = %d, want 65536", RunStatsMaxBytes)
	}
	if RunStatsMaxRecent != 32 {
		t.Fatalf("RunStatsMaxRecent = %d, want 32", RunStatsMaxRecent)
	}

	for i := 1; i <= 60; i++ {
		strategy := RunStrategyFullExecuted
		outcome := RunOutcomePassed
		fallback := ""
		planned, executed, reused, total := 4, 4, 0, 4
		switch {
		case i%10 == 0:
			outcome = RunOutcomeTimedOut
			strategy = RunStrategyImpactExecuted
			fallback = FallbackRatioExceeded
		case i%7 == 0:
			outcome = RunOutcomeCanceled
			strategy = RunStrategyScopedExecuted
			fallback = FallbackSharedPath
		case i%5 == 0:
			outcome = RunOutcomeBlocked
			strategy = RunStrategyTargeted
			fallback = FallbackMissingBaseline
		case i%3 == 0:
			strategy = RunStrategyImpactMixed
			planned, executed, reused, total = 3, 2, 1, 5
		case i%2 == 0:
			strategy = RunStrategyFullReused
			planned, executed, reused, total = 4, 0, 4, 4
		}
		err := RecordRunStats(path, RunStatsEntry{
			TS:         fmt.Sprintf("2026-12-29T00:%02d:00Z", i%60),
			Strategy:   strategy,
			Outcome:    outcome,
			Runner:     "go",
			DurationMS: int64(100 + i),
			PhaseMS: RunPhaseMS{
				GitHash: 10,
				Probe:   20,
				Select:  5,
				Exec:    int64(65 + i),
			},
			Planned:          planned,
			Executed:         executed,
			Reused:           reused,
			TotalTestable:    total,
			FallbackCategory: fallback,
		})
		if err != nil {
			t.Fatalf("RecordRunStats %d: %v", i, err)
		}
	}

	rec, status := LoadRunStatsStatus(path)
	if status != RunStatsOK {
		t.Fatalf("status = %v, want RunStatsOK", status)
	}
	if rec.Schema != RunStatsSchema {
		t.Fatalf("schema = %d, want %d", rec.Schema, RunStatsSchema)
	}
	if rec.TotalRuns != 60 {
		t.Fatalf("total_runs = %d, want 60", rec.TotalRuns)
	}
	if rec.Passed+rec.Blocked+rec.Canceled+rec.TimedOut != rec.TotalRuns {
		t.Fatalf("outcome sum mismatch: %+v", rec)
	}
	strategySum := rec.FullExecuted + rec.FullReused + rec.ImpactExecuted + rec.ImpactMixed +
		rec.ImpactReused + rec.ScopedExecuted + rec.ScopedNoTests + rec.Targeted + rec.Acceptance
	if strategySum != rec.TotalRuns {
		t.Fatalf("strategy sum %d != total_runs %d", strategySum, rec.TotalRuns)
	}
	if len(rec.Recent) != RunStatsMaxRecent {
		t.Fatalf("len(recent) = %d, want %d", len(rec.Recent), RunStatsMaxRecent)
	}
	if rec.Recent[0].DurationMS != 129 || rec.Recent[len(rec.Recent)-1].DurationMS != 160 {
		t.Fatalf("unexpected ring bounds: first=%d last=%d", rec.Recent[0].DurationMS, rec.Recent[len(rec.Recent)-1].DurationMS)
	}
	if rec.UnitsPlannedTotal <= 0 || rec.UnitsExecutedTotal <= 0 || rec.UnitsReusedTotal <= 0 {
		t.Fatalf("expected positive unit totals: %+v", rec)
	}
	for k := range rec.FallbackCounts {
		if !IsKnownFallbackCategory(k) {
			t.Fatalf("unexpected non-whitelisted fallback key %q", k)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > RunStatsMaxBytes {
		t.Fatalf("file size %d exceeds %d", info.Size(), RunStatsMaxBytes)
	}
}

func TestRunStatsSanitizesPrivacyFieldsAndWhitelists(t *testing.T) {
	dir := t.TempDir()
	path := RunStatsPath(dir)

	secret := "SUPER_SECRET_TOKEN_XYZ"
	hostPath := filepath.Join(dir, "private", "repo", "secret.go")
	err := RecordRunStats(path, RunStatsEntry{
		TS:               "not-a-timestamp",
		Strategy:         "invalid_" + secret,
		Outcome:          "weird_" + secret,
		Runner:           hostPath + " --flag=" + secret,
		DurationMS:       -5,
		PhaseMS:          RunPhaseMS{GitHash: -1, Probe: -2, Select: -3, Exec: -4},
		Planned:          -10,
		Executed:         -20,
		Reused:           -30,
		TotalTestable:    -40,
		FallbackCategory: "custom env " + secret + " " + hostPath,
	})
	if err != nil {
		t.Fatalf("RecordRunStats: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{secret, hostPath, "--flag", "invalid_", "weird_"} {
		if strings.Contains(string(raw), banned) {
			t.Fatalf("dfs-run-stats.json leaked %q: %s", banned, raw)
		}
	}
	rec, status := LoadRunStatsStatus(path)
	if status != RunStatsOK {
		t.Fatalf("status = %v, want RunStatsOK", status)
	}
	if rec.FallbackCounts[FallbackOther] != 1 || len(rec.FallbackCounts) != 1 {
		t.Fatalf("expected only fallback_counts[other]=1, got %+v", rec.FallbackCounts)
	}
	if rec.Recent[0].Runner != "unknown" {
		t.Fatalf("runner = %q, want unknown", rec.Recent[0].Runner)
	}
	if rec.Recent[0].DurationMS != 0 || rec.Recent[0].Planned != 0 || rec.Recent[0].PhaseMS.Exec != 0 {
		t.Fatalf("expected negative values clamped to 0, got %+v", rec.Recent[0])
	}
}

func TestRunStatsCorruptOversizeAndSchemaMismatch(t *testing.T) {
	dir := t.TempDir()
	path := RunStatsPath(dir)

	// Absent.
	if _, status := LoadRunStatsStatus(path); status != RunStatsAbsent {
		t.Fatalf("expected RunStatsAbsent, got %v", status)
	}

	// Corrupt JSON.
	if err := os.WriteFile(path, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, status := LoadRunStatsStatus(path); status != RunStatsCorrupt {
		t.Fatalf("expected RunStatsCorrupt for bad JSON, got %v", status)
	}

	// Wrong schema.
	wrongSchema, _ := json.Marshal(map[string]any{"schema": 99, "total_runs": 5})
	if err := os.WriteFile(path, wrongSchema, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, status := LoadRunStatsStatus(path); status != RunStatsCorrupt {
		t.Fatalf("expected RunStatsCorrupt for wrong schema, got %v", status)
	}

	// Oversize (> 64 KiB).
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", RunStatsMaxBytes+10)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, status := LoadRunStatsStatus(path); status != RunStatsCorrupt {
		t.Fatalf("expected RunStatsCorrupt for oversize file, got %v", status)
	}

	// Recording after corrupt/oversize resets cleanly to v1.
	if err := RecordRunStats(path, RunStatsEntry{
		TS:       "2026-12-29T00:00:00Z",
		Strategy: RunStrategyFullExecuted,
		Outcome:  RunOutcomePassed,
		Runner:   "go",
	}); err != nil {
		t.Fatalf("RecordRunStats recovery: %v", err)
	}
	rec, status := LoadRunStatsStatus(path)
	if status != RunStatsOK || rec.TotalRuns != 1 || rec.Passed != 1 {
		t.Fatalf("unexpected recovery record: status=%v rec=%+v", status, rec)
	}

	// Directory at target returns error instead of panicking.
	badPath := filepath.Join(dir, "dir-as-stats")
	if err := os.MkdirAll(badPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RecordRunStats(badPath, RunStatsEntry{Strategy: RunStrategyFullExecuted, Outcome: RunOutcomePassed}); err == nil {
		t.Fatal("expected error when stats path is a directory")
	}
}
