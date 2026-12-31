package testplan

import "testing"

func TestEvaluateGoUnitCachePolicy(t *testing.T) {
	snap := GoGraphSnapshot{
		Nodes: map[string]GoGraphNode{
			"example.com/app/pkg/a": {ImportPath: "example.com/app/pkg/a", Dir: "pkg/a", HasTests: true},
			"example.com/app/pkg/e2e": {
				ImportPath: "example.com/app/pkg/e2e", Dir: "pkg/e2e", HasTests: true,
			},
			"example.com/app/pkg/exec": {
				ImportPath: "example.com/app/pkg/exec", Dir: "pkg/exec", HasTests: true, DirectTestExec: true,
			},
			"example.com/app/pkg/empty": {ImportPath: "example.com/app/pkg/empty", Dir: "pkg/empty", HasTests: false},
		},
	}

	cases := []struct {
		name      string
		unitID    string
		in        GoUnitCachePolicyInput
		cacheable bool
		treeBound bool
	}{
		{
			name:      "plain testable package is cacheable",
			unitID:    "example.com/app/pkg/a",
			in:        GoUnitCachePolicyInput{AutoMode: true},
			cacheable: true,
		},
		{
			name:      "no-test package rejected",
			unitID:    "example.com/app/pkg/empty",
			in:        GoUnitCachePolicyInput{},
			cacheable: false,
		},
		{
			name:      "always_run dir rejected",
			unitID:    "example.com/app/pkg/a",
			in:        GoUnitCachePolicyInput{AlwaysRun: []string{"./pkg/a"}},
			cacheable: false,
		},
		{
			name:      "last_failed import path rejected",
			unitID:    "example.com/app/pkg/a",
			in:        GoUnitCachePolicyInput{LastFailedUnits: []string{"example.com/app/pkg/a"}},
			cacheable: false,
		},
		{
			name:      "auto-mode e2e path rejected",
			unitID:    "example.com/app/pkg/e2e",
			in:        GoUnitCachePolicyInput{AutoMode: true},
			cacheable: false,
		},
		{
			name:      "reviewed mode allows e2e when no trigger forbids it",
			unitID:    "example.com/app/pkg/e2e",
			in:        GoUnitCachePolicyInput{AutoMode: false},
			cacheable: true,
		},
		{
			name:      "auto-mode DirectTestExec rejected",
			unitID:    "example.com/app/pkg/exec",
			in:        GoUnitCachePolicyInput{AutoMode: true},
			cacheable: false,
		},
		{
			name:   "non-cacheable trigger rejected",
			unitID: "example.com/app/pkg/a",
			in: GoUnitCachePolicyInput{
				Triggers: []ImpactTriggerRule{{Name: "e2e", Packages: []string{"./pkg/a"}, Cacheable: false}},
			},
			cacheable: false,
		},
		{
			name:   "cacheable trigger binds whole tree",
			unitID: "example.com/app/pkg/a",
			in: GoUnitCachePolicyInput{
				Triggers: []ImpactTriggerRule{{Name: "cfg", Packages: []string{"./pkg/a"}, Cacheable: true}},
			},
			cacheable: true,
			treeBound: true,
		},
		{
			name:   "mixed cacheable and non-cacheable trigger fails closed",
			unitID: "example.com/app/pkg/a",
			in: GoUnitCachePolicyInput{
				Triggers: []ImpactTriggerRule{
					{Name: "cfg", Packages: []string{"./pkg/a"}, Cacheable: true},
					{Name: "uncached", Packages: []string{"example.com/app/pkg/a"}, Cacheable: false},
				},
			},
			cacheable: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			in.UnitID = tc.unitID
			in.Node = snap.Nodes[tc.unitID]
			in.Snap = &snap
			got := EvaluateGoUnitCachePolicy(in)
			if got.Cacheable != tc.cacheable || got.TreeBoundCache != tc.treeBound {
				t.Fatalf("policy=%+v want cacheable=%v treeBound=%v", got, tc.cacheable, tc.treeBound)
			}
		})
	}
}
