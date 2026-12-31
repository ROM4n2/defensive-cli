package check

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/ROM4n2/defensive-cli/v5/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

const defaultCIJobs = 2

// ciStep is one read-only CI audit unit. Run returns its events and failure verdict.
type ciStep struct {
	Name string
	Run  func() ([]Event, bool)
}

type ciStepResult struct {
	events []Event
	failed bool
}

// CI runs the read-only CI audit steps with bounded parallelism and deterministic output.
func CI(options Options) Result {
	return ciRun(context.Background(), options, defaultCIJobs)
}

func ciRun(ctx context.Context, options Options, jobs int) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	cfg, events, ok, unknownKey := loadCheckConfig(root, options.Version)
	if !ok {
		return configFailureResult(events, unknownKey)
	}
	names := []string{"hygiene", "structure", "map-status", "leak"}
	if options.Only != "" {
		names = []string{options.Only}
	}
	steps := make([]ciStep, 0, len(names))
	for _, name := range names {
		steps = append(steps, ciStep{
			Name: name,
			Run: func() ([]Event, bool) {
				return runCIStep(name, root, cfg, options)
			},
		})
	}

	stepEvents, failedNames := runCISteps(ctx, steps, jobs)
	allEvents := make([]Event, 0, len(stepEvents)+2)
	allEvents = append(allEvents, stepEvents...)
	if len(failedNames) > 0 {
		allEvents = append(allEvents,
			Event{Kind: EventBlock, Text: "ci gate failed: " + strings.Join(failedNames, ", ")},
			Event{Kind: EventNext, Text: "fix the findings above; this is the same command CI runs."},
		)
		return resultWithEvents(1, allEvents)
	}
	allEvents = append(allEvents, Event{Kind: EventPass, Text: fmt.Sprintf("ci: %s clean.", strings.Join(names, ", "))})
	return resultWithEvents(0, allEvents)
}

// runCISteps executes up to jobs steps concurrently using stdlib sync and fixed
// result slots so event bytes and failedNames order never depend on completion order.
// Queued steps are not dispatched once ctx is canceled; undispatched steps fail closed.
func runCISteps(ctx context.Context, steps []ciStep, jobs int) ([]Event, []string) {
	allEvents := make([]Event, 0)
	failedNames := make([]string, 0)
	if len(steps) == 0 {
		return allEvents, failedNames
	}
	if jobs < 1 {
		jobs = 1
	}
	if jobs > len(steps) {
		jobs = len(steps)
	}

	slots := make([]ciStepResult, len(steps))
	for i, step := range steps {
		slots[i] = ciStepResult{
			events: errorEvents(fmt.Sprintf("%s: canceled before execution", step.Name), fixInputAction),
			failed: true,
		}
	}

	next := 0
	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(jobs)
	for range jobs {
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if ctx.Err() != nil || next >= len(steps) {
					mu.Unlock()
					return
				}
				idx := next
				next++
				mu.Unlock()

				events, failed := runCISlot(steps[idx])
				slots[idx] = ciStepResult{events: events, failed: failed}
			}
		}()
	}
	wg.Wait()

	for i, slot := range slots {
		allEvents = append(allEvents, slot.events...)
		if slot.failed {
			failedNames = append(failedNames, steps[i].Name)
		}
	}
	return allEvents, failedNames
}

func runCISlot(step ciStep) (events []Event, failed bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			events = append(events, errorEvents(fmt.Sprintf("%s: internal error: %v", step.Name, recovered), fixInputAction)...)
			failed = true
		}
	}()
	return step.Run()
}

func runCIStep(name, root string, cfg config.Config, options Options) ([]Event, bool) {
	switch name {
	case "hygiene":
		events, failed, fatal := runHygieneAudit(root, cfg.GateHygiene, false)
		if fatal != nil {
			return append(events, errorEvents(fatal.Error(), fixInputAction)...), true
		}
		if failed {
			events = append(events, Event{Kind: EventFail, Text: "step: hygiene"})
			return events, true
		}
		if options.RatchetGuard {
			guardEvents, guardFailed, guardFatal := runHygieneRatchetGuard(root)
			if guardFatal != nil {
				return append(events, errorEvents(guardFatal.Error(), fixInputAction)...), true
			}
			events = append(events, guardEvents...)
			if guardFailed {
				events = append(events, Event{Kind: EventFail, Text: "step: hygiene ratchet"})
				return events, true
			}
		}
		return events, false
	case "structure":
		var stepEvents []Event
		var failed bool
		var fatal error
		if options.StructureBase != nil {
			stepEvents, failed, fatal = runStructureDelta(root, *options.StructureBase)
		} else {
			stepEvents, failed, fatal = runStructureAudit(root)
		}
		if fatal != nil {
			return append(stepEvents, errorEvents(fatal.Error(), fixInputAction)...), true
		}
		if options.Only == "" && options.StructureBase == nil && !failed && len(stepEvents) == 1 && stepEvents[0].Kind == EventSkip {
			stepEvents = nil
		}
		events := stepEvents
		if failed {
			events = append(events, Event{Kind: EventFail, Text: "step: structure"})
			return events, true
		}
		if options.RatchetGuard {
			guardEvents, guardFailed, guardFatal := runStructureRatchetGuard(root)
			if guardFatal != nil {
				return append(events, errorEvents(guardFatal.Error(), fixInputAction)...), true
			}
			events = append(events, guardEvents...)
			if guardFailed {
				events = append(events, Event{Kind: EventFail, Text: "step: structure ratchet"})
				return events, true
			}
		}
		return events, false
	case "map-status":
		return runMapStatus(root, cfg)
	case "leak":
		allowlist, err := loadLeakAllowlist(root)
		if err != nil {
			return errorEvents("leak allowlist unreadable: "+err.Error(), fixInputAction), true
		}
		extra, err := leak.CompileExtraPatterns(cfg.LeakExtraPatterns)
		if err != nil {
			return errorEvents(err.Error(), fixInputAction), true
		}
		events, failed := runLeakTree(root, allowlist, extra)
		if failed {
			events = append(events, Event{Kind: EventFail, Text: "step: leak(tree)"})
			return events, true
		}
		return events, false
	default:
		return errorEvents("unknown check step: "+name, fixInputAction), true
	}
}
