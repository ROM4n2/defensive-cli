package run

import (
	"path/filepath"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
)

// uncachedImpactInvocations is used only for canonical Go commands with
// confirmed empty GOFLAGS. The same argv is fingerprinted and executed.
func uncachedImpactInvocations(invocations []invocation) []invocation {
	out := make([]invocation, 0, len(invocations))
	for _, inv := range invocations {
		out = append(out, invocation{
			Argv:  engine.TestCommand(engine.UncachedGoTestCommand(inv.Argv, "")),
			Label: inv.Label,
		})
	}
	return out
}

// fullFallbackInvocations preserves noncanonical commands and effective
// GOFLAGS (including persistent go env configuration). Where the flags can be
// read, disable native result caching without overriding an explicit count.
// When the probe fails, the configured command is kept intact and the actual
// native evidence must still prove it wasn't served from cache.
func fullFallbackInvocations(root string, invocations []invocation, deadline time.Time) []invocation {
	end := time.Now().Add(3 * time.Second)
	if !deadline.IsZero() && deadline.Before(end) {
		end = deadline
	}
	out := make([]invocation, 0, len(invocations))
	for _, inv := range invocations {
		argv := inv.Argv
		dir := root
		if inv.Label != "" {
			dir = filepath.Join(root, filepath.FromSlash(inv.Label))
		}
		if len(argv) > 0 {
			if env, ok := runJSONProbe(argv[0], []string{"env", "-json", "GOFLAGS"}, dir, end); ok {
				if flags, ok := env["GOFLAGS"].(string); ok {
					argv = engine.UncachedGoTestCommand(argv, flags)
				}
			}
		}
		out = append(out, invocation{Argv: engine.TestCommand(argv), Label: inv.Label})
	}
	return out
}

// fullImpactUsesNativeCache checks the raw native package evidence, rather
// than guessing freshness from the invocation or the display output.
// runEvidence has already rejected missing or malformed native evidence.
func fullImpactUsesNativeCache(results []process.Result) bool {
	for _, proc := range results {
		if !engine.IsGoTest(proc.Argv) {
			continue
		}
		packages, ok := engine.NativeGoPackageEvidence(proc.Stdout)
		if !ok {
			return true
		}
		for _, evidence := range packages {
			if evidence.Cached {
				return true
			}
		}
	}
	return false
}
