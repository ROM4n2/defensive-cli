package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func TestClassifyFallbackReasonWhitelist(t *testing.T) {
	runTestParallel(t)
	cases := []struct {
		reason string
		want   string
	}{
		{"", ""},
		{"missing or unreadable impact baseline", storage.FallbackMissingBaseline},
		{"no verified receipt to scope from", storage.FallbackMissingBaseline},
		{"fresh run bypasses impact selection", storage.FallbackFreshFlag},
		{"CI environment disables impact selection", storage.FallbackCIEnv},
		{"env_keys policy changed", storage.FallbackPolicyChanged},
		{"env changed under [tests.cache].env_keys allowlist", storage.FallbackEnvChanged},
		{"env changed under [tests.cache].strict_env", storage.FallbackEnvChanged},
		{"env changed under full-env policy; review and set [tests.cache].env_keys", storage.FallbackEnvChanged},
		{"test command changed", storage.FallbackCommandChanged},
		{"custom go test flags require full run", storage.FallbackCommandChanged},
		{"toolchain inputs changed", storage.FallbackToolsChanged},
		{"cannot probe Go toolchain inputs", storage.FallbackToolsChanged},
		{"mixed repository requires full suite", storage.FallbackMixedOrNested},
		{"multi-module repository falls back to full suite", storage.FallbackMixedOrNested},
		{"shared path changed: go.mod", storage.FallbackSharedPath},
		{"deleted file changed: foo/bar.go", storage.FallbackDeleteOrRename},
		{"renamed/copied file changed: a.go -> b.go", storage.FallbackDeleteOrRename},
		{"unowned file changed: docs/secret.md", storage.FallbackUnownedFile},
		{"unmatched changed path: SECRET_PATH/file.go", storage.FallbackUnownedFile},
		{"impact selection exceeds max_affected_ratio 0.6", storage.FallbackRatioExceeded},
		{"completely unknown reason with SECRET_ENV=hunter2 /tmp/path", storage.FallbackOther},
	}
	for _, tc := range cases {
		got := classifyFallbackReason(tc.reason)
		if got != tc.want {
			t.Errorf("classifyFallbackReason(%q) = %q, want %q", tc.reason, got, tc.want)
		}
		if got != "" && !storage.IsKnownFallbackCategory(got) {
			t.Errorf("classifyFallbackReason(%q) returned non-whitelisted %q", tc.reason, got)
		}
	}
}

func TestRunStatsCollectorRecordsOnCanceledContextAndNeverTouchesEvents(t *testing.T) {
	runTestParallel(t)
	repo := initTestRepo(t)
	gd := filepath.Join(repo, ".git")

	// Seed an anomaly in dfs-cli-events.jsonl that must stay untouched.
	eventsPath := storage.CLIEventsPath(gd)
	if err := storage.AppendCLIEvent(eventsPath, storage.CLIEvent{
		Timestamp: "2026-12-29T00:00:00Z",
		Severity:  storage.CLIEventSeverityError,
		Kind:      storage.CLIEventCleanupIncomplete,
		Command:   "run",
		Version:   "5.2.2",
		Detail:    "sentinel anomaly",
	}); err != nil {
		t.Fatal(err)
	}
	beforeEvents, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate canceled Run teardown: collector writes synchronously without ctx.
	stats := newRunStatsCollector()
	stats.setGitDir(gd)
	stats.setRunner("go")
	stats.setStrategy(storage.RunStrategyImpactExecuted)
	stats.setFallback("shared path changed: /private/path/secret.go")
	stats.setUnits(2, 2, 0, 5)
	stats.addGitHash(time.Now().Add(-2 * time.Millisecond))
	stats.addProbe(time.Now().Add(-3 * time.Millisecond))
	stats.addSelect(time.Now().Add(-1 * time.Millisecond))
	stats.addExec(time.Now().Add(-5 * time.Millisecond))
	stats.setOutcome(storage.RunOutcomeCanceled)

	out := blocked("run: canceled; no new receipt was issued.", "re-run `dfs-cli run` when ready.")
	stats.finish(repo, &out)
	// Second finish call must be a no-op (recorded once).
	stats.finish(repo, &out)

	rec, status := storage.LoadRunStatsStatus(storage.RunStatsPath(gd))
	if status != storage.RunStatsOK || rec.TotalRuns != 1 || rec.Canceled != 1 || rec.ImpactExecuted != 1 {
		t.Fatalf("unexpected stats after cancel: status=%v rec=%+v", status, rec)
	}
	if rec.FallbackCounts[storage.FallbackSharedPath] != 1 {
		t.Fatalf("expected shared_path=1, got %+v", rec.FallbackCounts)
	}
	if rec.Recent[0].PhaseMS.Exec < 0 || rec.Recent[0].Planned != 2 {
		t.Fatalf("unexpected entry: %+v", rec.Recent[0])
	}
	afterEvents, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterEvents) != string(beforeEvents) {
		t.Fatalf("dfs-run-stats modified dfs-cli-events.jsonl:\nbefore=%s\nafter=%s", beforeEvents, afterEvents)
	}
}

func TestRunStatsCollectorResolvesStrategies(t *testing.T) {
	runTestParallel(t)
	c := newRunStatsCollector()
	cases := []struct {
		name     string
		preset   string
		out      Result
		expected string
	}{
		{"targeted", "", Result{Kind: KindTargeted}, storage.RunStrategyTargeted},
		{"acceptance", "", Result{Kind: KindVerifiedRepository, Scope: "acceptance"}, storage.RunStrategyAcceptance},
		{"full_reused", "", Result{Kind: KindReused, Scope: "all"}, storage.RunStrategyFullReused},
		{"impact_reused", "", Result{Kind: KindReused, Scope: "impact:2/5"}, storage.RunStrategyImpactReused},
		{"impact_mixed", "", Result{Kind: KindVerified, Scope: "impact:2/5", Source: receipt.ProvenanceMixed}, storage.RunStrategyImpactMixed},
		{"impact_executed", "", Result{Kind: KindVerified, Scope: "impact:2/5", Source: receipt.ProvenanceExecuted}, storage.RunStrategyImpactExecuted},
		{"scoped_no_tests", storage.RunStrategyScopedNoTests, Result{Kind: KindVerified, Scope: testplan.DocsOnlyLabel}, storage.RunStrategyScopedNoTests},
		{"scoped_executed", storage.RunStrategyScopedExecuted, Result{Kind: KindVerified, Scope: "scoped:unit"}, storage.RunStrategyScopedExecuted},
		{"full_executed", "", Result{Kind: KindVerified, Scope: "all"}, storage.RunStrategyFullExecuted},
	}
	for _, tc := range cases {
		c.strategy = tc.preset
		if got := c.resolveStrategy(tc.out); got != tc.expected {
			t.Errorf("%s: resolveStrategy = %q, want %q", tc.name, got, tc.expected)
		}
	}
}

func TestRunWithCanceledContextRecordsStats(t *testing.T) {
	runTestParallel(t)
	repo := initTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/cancelstats\n\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "slow_test.go"), []byte("package cancelstats\nimport (\n\t\"testing\"\n\t\"time\"\n)\nfunc TestSlow(t *testing.T) { time.Sleep(5 * time.Second) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := Run(Options{Context: ctx, ExplicitCwd: repo, Version: "5.2.2"})
	if res.ExitCode != 1 {
		t.Fatalf("expected canceled run to exit 1, got %+v", res)
	}
	raw, err := os.ReadFile(storage.RunStatsPath(filepath.Join(repo, ".git")))
	if err != nil {
		t.Fatalf("expected dfs-run-stats.json after canceled run: %v", err)
	}
	if strings.Contains(string(raw), repo) {
		t.Fatalf("dfs-run-stats.json leaked repo path %q: %s", repo, raw)
	}
	rec, status := storage.LoadRunStatsStatus(storage.RunStatsPath(filepath.Join(repo, ".git")))
	if status != storage.RunStatsOK || rec.TotalRuns != 1 || rec.Canceled != 1 {
		t.Fatalf("expected canceled=1 after canceled context, got status=%v rec=%+v", status, rec)
	}

	timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer timeoutCancel()
	timeoutRes := Run(Options{Context: timeoutCtx, ExplicitCwd: repo, Version: "5.2.2"})
	if timeoutRes.ExitCode != 1 {
		t.Fatalf("expected timed-out run to exit 1, got %+v", timeoutRes)
	}
	rec2, status2 := storage.LoadRunStatsStatus(storage.RunStatsPath(filepath.Join(repo, ".git")))
	if status2 != storage.RunStatsOK || rec2.TotalRuns != 2 || rec2.Canceled != 1 || rec2.TimedOut != 1 {
		t.Fatalf("expected canceled=1 timed_out=1, got status=%v rec=%+v", status2, rec2)
	}
}

func TestScopedFallbackDoesNotPolluteImpactOrReuseStats(t *testing.T) {
	clearImpactTestCIEnv(t)

	t.Run("scopes_and_impact_reuse_and_impact_exec", func(t *testing.T) {
		repo := initStrictEnvGoRepo(t, `
[tests]
command = ["go", "test", "./..."]

[[tests.scopes.rules]]
name = "pkg-a-tests"
paths = ["pkg/a/*_test.go"]
command = ["go", "test", "-count=1", "./pkg/a"]

[tests.impact]
enabled = true

[tests.cache]
max_full_entries = 8
strict_env = true
`)
		statsPath := storage.RunStatsPath(filepath.Join(repo, ".git"))

		r1 := Run(Options{ExplicitCwd: repo, Version: "5.7.0"})
		if r1.ExitCode != 0 {
			t.Fatalf("run 1 failed: %+v", r1)
		}

		// Same tree: runScoped returns "no changed paths", runAdmittedImpact hits full_reused.
		r2 := Run(Options{ExplicitCwd: repo, Version: "5.7.0"})
		if r2.ExitCode != 0 || r2.Kind != KindReused {
			t.Fatalf("run 2 expected KindReused exit 0, got %+v", r2)
		}
		rec2, status2 := storage.LoadRunStatsStatus(statsPath)
		if status2 != storage.RunStatsOK || rec2.FullReused != 1 {
			t.Fatalf("run 2 unexpected stats: status=%v rec=%+v", status2, rec2)
		}
		last2 := rec2.Recent[len(rec2.Recent)-1]
		if last2.Strategy != storage.RunStrategyFullReused || last2.FallbackCategory != "" || rec2.FallbackCounts[storage.FallbackOther] != 0 {
			t.Fatalf("run 2 leaked fallback into full_reused: last=%+v counts=%+v", last2, rec2.FallbackCounts)
		}

		// Production edit: runScoped returns "unmatched changed path: pkg/a/a.go", runAdmittedImpact runs impact:1/2.
		if err := os.WriteFile(filepath.Join(repo, "pkg/a/a.go"), []byte("package a\n// change\nfunc Val() int { return 1 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r3 := Run(Options{ExplicitCwd: repo, Version: "5.7.0"})
		if r3.ExitCode != 0 || !strings.HasPrefix(r3.Scope, "impact:") {
			t.Fatalf("run 3 expected impact run exit 0, got %+v", r3)
		}
		rec3, status3 := storage.LoadRunStatsStatus(statsPath)
		if status3 != storage.RunStatsOK {
			t.Fatalf("run 3 unexpected stats status=%v rec=%+v", status3, rec3)
		}
		last3 := rec3.Recent[len(rec3.Recent)-1]
		if last3.Strategy != storage.RunStrategyImpactExecuted || last3.FallbackCategory != "" || rec3.FallbackCounts[storage.FallbackUnownedFile] != 0 {
			t.Fatalf("run 3 leaked fallback into impact_executed: last=%+v counts=%+v", last3, rec3.FallbackCounts)
		}
	})

	t.Run("scopes_only_true_fallback_still_recorded", func(t *testing.T) {
		repo := initStrictEnvGoRepo(t, `
[tests]
command = ["go", "test", "./..."]

[[tests.scopes.rules]]
name = "pkg-a-tests"
paths = ["pkg/a/*_test.go"]
command = ["go", "test", "-count=1", "./pkg/a"]

[tests.impact]
enabled = false
`)
		statsPath := storage.RunStatsPath(filepath.Join(repo, ".git"))

		r1 := Run(Options{ExplicitCwd: repo, Version: "5.7.0"})
		if r1.ExitCode != 0 {
			t.Fatalf("run 1 failed: %+v", r1)
		}
		rec1, status1 := storage.LoadRunStatsStatus(statsPath)
		if status1 != storage.RunStatsOK {
			t.Fatalf("run 1 unexpected stats status=%v rec=%+v", status1, rec1)
		}
		if last1 := rec1.Recent[len(rec1.Recent)-1]; last1.FallbackCategory != storage.FallbackMissingBaseline {
			t.Fatalf("run 1 expected missing_baseline fallback, got %+v", last1)
		}

		if err := os.WriteFile(filepath.Join(repo, "pkg/a/a.go"), []byte("package a\n// change\nfunc Val() int { return 1 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r2 := Run(Options{ExplicitCwd: repo, Version: "5.7.0"})
		if r2.ExitCode != 0 || r2.Scope != "all" || !strings.Contains(r2.Notice, "unmatched changed path") {
			t.Fatalf("run 2 expected full fallback with notice, got %+v", r2)
		}
		rec2, status2 := storage.LoadRunStatsStatus(statsPath)
		if status2 != storage.RunStatsOK {
			t.Fatalf("run 2 unexpected stats status=%v rec=%+v", status2, rec2)
		}
		last2 := rec2.Recent[len(rec2.Recent)-1]
		if last2.Strategy != storage.RunStrategyFullExecuted || last2.FallbackCategory != storage.FallbackUnownedFile || rec2.FallbackCounts[storage.FallbackUnownedFile] != 1 {
			t.Fatalf("run 2 expected unowned_file fallback, got last=%+v counts=%+v", last2, rec2.FallbackCounts)
		}
	})

	t.Run("scopes_and_reuse_full_reused_clears_fallback", func(t *testing.T) {
		repo := initStrictEnvGoRepo(t, `
[tests]
command = ["go", "test", "./..."]
reuse_full = true

[[tests.scopes.rules]]
name = "pkg-a-tests"
paths = ["pkg/a/*_test.go"]
command = ["go", "test", "-count=1", "./pkg/a"]

[tests.impact]
enabled = false
`)
		statsPath := storage.RunStatsPath(filepath.Join(repo, ".git"))

		r1 := Run(Options{ExplicitCwd: repo, Version: "5.7.0"})
		if r1.ExitCode != 0 {
			t.Fatalf("run 1 failed: %+v", r1)
		}
		r2 := Run(Options{ExplicitCwd: repo, Version: "5.7.0"})
		if r2.ExitCode != 0 || r2.Kind != KindReused {
			t.Fatalf("run 2 expected KindReused exit 0, got %+v", r2)
		}
		rec2, status2 := storage.LoadRunStatsStatus(statsPath)
		if status2 != storage.RunStatsOK || rec2.FullReused != 1 {
			t.Fatalf("run 2 unexpected stats: status=%v rec=%+v", status2, rec2)
		}
		last2 := rec2.Recent[len(rec2.Recent)-1]
		if last2.Strategy != storage.RunStrategyFullReused || last2.FallbackCategory != "" || rec2.FallbackCounts[storage.FallbackOther] != 0 {
			t.Fatalf("run 2 leaked fallback into full_reused: last=%+v counts=%+v", last2, rec2.FallbackCounts)
		}
	})
}
