package testplan

import (
	"slices"
	"strings"
	"testing"
)

func TestSelectNodeImpactNormalAndCacheableFalse(t *testing.T) {
	dec := SelectNodeImpact(NodeImpactInput{
		Adapter:          "vitest",
		Changes:          []TreeChange{{Status: "M", Path: "src/math.ts"}},
		ChangeOK:         true,
		RelatedFiles:     []string{"src/math.test.ts", "src/calc.test.ts"},
		RelatedOK:        true,
		TotalTestable:    5,
		KnownTestFiles:   []string{"src/math.test.ts", "src/calc.test.ts", "src/a.test.ts", "src/b.test.ts", "src/c.test.ts"},
		MaxAffectedRatio: 0.6,
	})
	if dec.Fallback {
		t.Fatalf("unexpected fallback: %s", dec.FallbackReason)
	}
	if len(dec.Units) != 2 || dec.TotalTestable != 5 {
		t.Fatalf("unexpected decision: %+v", dec)
	}
	for _, unit := range dec.Units {
		if unit.Cacheable {
			t.Fatalf("node unit %s must NEVER be Cacheable (ADR-0007)", unit.ID)
		}
	}
	wantIDs := []string{"src/calc.test.ts", "src/math.test.ts"}
	gotIDs := []string{dec.Units[0].ID, dec.Units[1].ID}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("ids = %v, want %v", gotIDs, wantIDs)
	}
}

func TestSelectNodeImpactFallbacks(t *testing.T) {
	base := NodeImpactInput{
		Adapter:          "jest",
		Changes:          []TreeChange{{Status: "M", Path: "src/app.js"}},
		ChangeOK:         true,
		RelatedFiles:     []string{"src/app.test.js"},
		RelatedOK:        true,
		TotalTestable:    4,
		KnownTestFiles:   []string{"src/app.test.js", "src/b.test.js", "src/c.test.js", "src/d.test.js"},
		MaxAffectedRatio: 0.6,
	}

	cases := []struct {
		name   string
		mutate func(*NodeImpactInput)
		needle string
	}{
		{"change-not-ok", func(in *NodeImpactInput) { in.ChangeOK = false }, "changed paths"},
		{"empty-changes", func(in *NodeImpactInput) { in.Changes = nil }, "no changed"},
		{"empty-related-list", func(in *NodeImpactInput) { in.RelatedFiles = nil }, "empty"},
		{"related-probe-failed", func(in *NodeImpactInput) { in.RelatedOK = false; in.RelatedError = "probe timeout" }, "probe timeout"},
		{"deleted-file", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "D", Path: "src/old.js"}} }, "deleted"},
		{"renamed-file", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "R100", Path: "src/new.js"}} }, "renamed"},
		{"node-shared-tsconfig", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "tsconfig.json"}} }, "shared"},
		{"node-shared-lockfile", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "pnpm-lock.yaml"}} }, "shared"},
		{"node-shared-vitest-cfg", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "vitest.config.ts"}} }, "shared"},
		{"node-shared-jest-cfg", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "jest.config.cjs"}} }, "shared"},
		{"node-shared-pnpm-workspace", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "pnpm-workspace.yaml"}} }, "shared"},
		{"node-shared-turbo", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "turbo.json"}} }, "shared"},
		{"node-shared-nx", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "nx.json"}} }, "shared"},
		{"node-shared-nested-pkg", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "packages/core/package.json"}} }, "shared"},
		{"node-shared-nested-vitest-cfg", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "packages/app/vitest.config.ts"}} }, "shared"},
		{"node-shared-nested-tsconfig", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: "packages/core/tsconfig.json"}} }, "shared"},
		{"default-shared-dfs", func(in *NodeImpactInput) { in.Changes = []TreeChange{{Status: "M", Path: ".dfs.toml"}} }, "shared"},
		{"custom-shared-path", func(in *NodeImpactInput) {
			in.SharedPaths = []string{"fixtures/global/**"}
			in.Changes = []TreeChange{{Status: "M", Path: "fixtures/global/seed.json"}}
		}, "shared"},
		{"trigger-all", func(in *NodeImpactInput) {
			in.Triggers = []ImpactTriggerRule{{Name: "schema", Paths: []string{"schema/**"}, All: true}}
			in.Changes = []TreeChange{{Status: "M", Path: "schema/api.json"}}
		}, "schema"},
		{"ratio-exceeded", func(in *NodeImpactInput) {
			in.RelatedFiles = []string{"src/app.test.js", "src/b.test.js", "src/c.test.js"}
		}, "max_affected_ratio"},
		{"missing-last-failed-unit", func(in *NodeImpactInput) {
			in.LastFailedUnits = []string{"src/deleted.test.js"}
		}, "last failed"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.mutate(&in)
			dec := SelectNodeImpact(in)
			if !dec.Fallback {
				t.Fatalf("expected fallback for %s, got %+v", tc.name, dec)
			}
			if !strings.Contains(strings.ToLower(dec.FallbackReason), strings.ToLower(tc.needle)) {
				t.Fatalf("reason %q lacks %q", dec.FallbackReason, tc.needle)
			}
		})
	}
}

func TestSelectNodeImpactTriggersAlwaysRunAndLastFailed(t *testing.T) {
	dec := SelectNodeImpact(NodeImpactInput{
		Adapter:      "vitest",
		Changes:      []TreeChange{{Status: "M", Path: "schema/user.json"}},
		ChangeOK:     true,
		RelatedFiles: []string{"src/user.test.ts"},
		RelatedOK:    true,
		Triggers: []ImpactTriggerRule{
			{Name: "contract", Paths: []string{"schema/**"}, Targets: []string{"tests/contract.test.ts"}, Cacheable: true},
		},
		AlwaysRun:        []string{"tests/smoke.test.ts"},
		LastFailedUnits:  []string{"tests/flaky.test.ts"},
		TotalTestable:    10,
		KnownTestFiles:   []string{"src/user.test.ts", "tests/contract.test.ts", "tests/smoke.test.ts", "tests/flaky.test.ts"},
		MaxAffectedRatio: 0.6,
	})
	if dec.Fallback {
		t.Fatalf("unexpected fallback: %s", dec.FallbackReason)
	}
	if !slices.Equal(dec.MatchedTriggers, []string{"contract"}) {
		t.Fatalf("matched triggers = %v", dec.MatchedTriggers)
	}
	if len(dec.Units) != 4 {
		t.Fatalf("units = %+v, want 4", dec.Units)
	}
	for _, u := range dec.Units {
		if u.Cacheable {
			t.Fatalf("unit %s must have Cacheable=false even when trigger sets cacheable=true", u.ID)
		}
	}
}
