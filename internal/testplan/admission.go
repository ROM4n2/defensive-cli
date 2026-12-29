package testplan

import (
	"fmt"
	"sort"
	"strings"
)

// AdmissionVerdict classifies whether a bare run should proceed with full-only
// execution, enter automatic impact selection, or block due to mixed/nested layout.
type AdmissionVerdict int

const (
	AdmissionFullOnly AdmissionVerdict = iota
	AdmissionAutoImpact
	AdmissionBlockMixedOrNested
)

// AdmissionInput carries static repository and config facts for a pure
// auto-admission decision (Direction A: default auto-admission + Q1 honesty).
type AdmissionInput struct {
	TestCommandExplicit bool
	FastCommandSet      bool
	Acceptance          bool
	HasTarget           bool
	HasFilter           bool
	EngineName          string
	RootEngines         []string
	ForeignMarkers      []string
	Nested              []DiscoveryCandidate
	GoModuleCount       int
	NodeRunner          string
	NodeAmbiguous       bool
	PythonRunner        string
	ImpactMode          string
	ImpactEnabled       bool
	ImpactEnabledSet    bool
	ImpactAdapter       string
	CacheConfigured     bool
	ReuseFull           bool
	Resume              bool
	ScopesEnabled       bool
	Fresh               bool
	CI                  bool
}

// AdmissionDecision is the deterministic outcome of EvaluateAutoAdmission.
type AdmissionDecision struct {
	Verdict       AdmissionVerdict
	AutoMode      bool
	Reviewed      bool
	Reason        string
	Action        string
	DetectedItems []string
}

func mixedOrNestedItems(input AdmissionInput) []string {
	seen := make(map[string]bool)
	add := func(item string) {
		item = strings.TrimSpace(item)
		if item != "" {
			seen[item] = true
		}
	}
	hasRootGo := len(input.RootEngines) == 1 && strings.EqualFold(input.RootEngines[0], "go")
	if len(input.RootEngines) > 1 {
		for _, eng := range input.RootEngines {
			add(strings.ToLower(eng))
		}
	}
	for _, marker := range input.ForeignMarkers {
		add(marker)
	}
	for _, cand := range input.Nested {
		if cand.RuntimeOnly {
			continue
		}
		if hasRootGo && strings.EqualFold(cand.Engine, "go") {
			continue
		}
		add(fmt.Sprintf("%s (%s)", cand.Path, cand.Engine))
	}
	if len(seen) == 0 {
		return nil
	}
	items := make([]string, 0, len(seen))
	for item := range seen {
		items = append(items, item)
	}
	sort.Strings(items)
	return items
}

func isMixedOrNestedBlock(input AdmissionInput) ([]string, bool) {
	if input.TestCommandExplicit || input.FastCommandSet {
		return nil, false
	}
	items := mixedOrNestedItems(input)
	if len(items) == 0 {
		return nil, false
	}
	hasRootGo := len(input.RootEngines) == 1 && strings.EqualFold(input.RootEngines[0], "go")
	if len(input.RootEngines) > 1 || len(input.ForeignMarkers) > 0 {
		return items, true
	}
	for _, cand := range input.Nested {
		if cand.RuntimeOnly {
			continue
		}
		if !hasRootGo || !strings.EqualFold(cand.Engine, "go") {
			return items, true
		}
	}
	return nil, false
}

func hasBlockingNestedForRoot(nested []DiscoveryCandidate, rootEng string) bool {
	isGo := strings.EqualFold(rootEng, "go")
	for _, cand := range nested {
		if cand.RuntimeOnly {
			continue
		}
		if isGo && strings.EqualFold(cand.Engine, "go") {
			continue
		}
		return true
	}
	return false
}

// EvaluateAutoAdmission decides whether a bare run should block on mixed/nested
// layouts (Q1 Option A), auto-admit single-ecosystem impact selection, or stay
// full-only.
func EvaluateAutoAdmission(input AdmissionInput) AdmissionDecision {
	disabled := input.ImpactMode == "off" || (input.ImpactEnabledSet && !input.ImpactEnabled)
	reviewed := input.ImpactMode == "on" || input.ImpactEnabled
	autoMode := !disabled && !reviewed

	if input.Acceptance || input.HasTarget || input.HasFilter {
		return AdmissionDecision{Verdict: AdmissionFullOnly, Reviewed: reviewed}
	}

	if items, block := isMixedOrNestedBlock(input); block {
		return AdmissionDecision{
			Verdict:       AdmissionBlockMixedOrNested,
			DetectedItems: items,
			Reason:        fmt.Sprintf("run: mixed or nested project layout requires explicit test configuration (%s).", strings.Join(items, ", ")),
			Action:        "use `dfs-cli run <target>` for targeted feedback now, or run `dfs-cli inspect --toml` / `dfs-cli inspect --schema` to draft a `[tests].command` update for user approval.",
		}
	}

	if disabled {
		return AdmissionDecision{Verdict: AdmissionFullOnly, AutoMode: false, Reviewed: false}
	}
	if reviewed {
		return AdmissionDecision{Verdict: AdmissionAutoImpact, AutoMode: false, Reviewed: true}
	}

	// Auto mode (neither explicit opt-in nor explicit opt-out).
	if input.FastCommandSet || input.ReuseFull || input.Resume || input.ScopesEnabled {
		return AdmissionDecision{Verdict: AdmissionFullOnly, AutoMode: false, Reviewed: false}
	}
	if len(input.RootEngines) != 1 || len(input.ForeignMarkers) > 0 || hasBlockingNestedForRoot(input.Nested, input.RootEngines[0]) {
		return AdmissionDecision{Verdict: AdmissionFullOnly, AutoMode: false, Reviewed: false}
	}

	rootEng := strings.ToLower(input.RootEngines[0])
	switch rootEng {
	case "go":
		if strings.EqualFold(input.EngineName, "go") && input.GoModuleCount >= 1 {
			return AdmissionDecision{Verdict: AdmissionAutoImpact, AutoMode: autoMode, Reviewed: false}
		}
	case "python":
		if strings.EqualFold(input.EngineName, "pytest") && strings.EqualFold(input.PythonRunner, "pytest") {
			return AdmissionDecision{Verdict: AdmissionAutoImpact, AutoMode: autoMode, Reviewed: false}
		}
	case "node":
		eng := strings.ToLower(input.EngineName)
		if (eng == "node" || eng == "vitest" || eng == "jest") &&
			!input.NodeAmbiguous &&
			(input.NodeRunner == "vitest" || input.NodeRunner == "jest") {
			return AdmissionDecision{Verdict: AdmissionAutoImpact, AutoMode: autoMode, Reviewed: false}
		}
	}
	return AdmissionDecision{Verdict: AdmissionFullOnly, AutoMode: false, Reviewed: false}
}
