package testplan

func triggerTargets(trigger ImpactTriggerRule) []string {
	if len(trigger.Targets) > 0 {
		return trigger.Targets
	}
	return trigger.Packages
}

// A configured cacheable trigger declares an edge outside the import graph.
// Bind its target's cache to the entire tracked tree, not just imported blobs.
// Do this even when the trigger did not match this particular delta: otherwise
// a native-only key could revive an unsafe legacy proof from a triggered run.
func markTreeBoundTriggerUnits(units map[string]*SelectedUnit, triggers []ImpactTriggerRule, snap *GoGraphSnapshot) {
	for _, trigger := range triggers {
		if trigger.All || !trigger.Cacheable {
			continue
		}
		for _, pkg := range triggerTargets(trigger) {
			if unit := units[resolveUnitID(pkg, snap)]; unit != nil {
				unit.TreeBoundCache = true
			}
		}
	}
}
