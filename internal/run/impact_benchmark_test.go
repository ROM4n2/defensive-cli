package run

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

// Opt-in only: one native metadata probe and a synthetic changed-source path
// in this actual repository. This does not generate a full receipt or test
// the packages, and is not a claimed speedup over a full test run.
func BenchmarkGoImpactSelf(b *testing.B) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		b.Fatal("cannot locate source")
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	for i := 0; i < b.N; i++ {
		packages, reason := probeImpactPackages(root)
		if reason != "" {
			b.Fatal(reason)
		}
		candidates, ok := testplan.GoImpactCandidates(root, packages, []string{"internal/config/inspect.go"})
		if !ok {
			b.Fatal("could not map hypothetical changed file")
		}
		b.ReportMetric(float64(len(packages)), "graph-records")
		b.ReportMetric(float64(len(candidates)), "candidates")
		b.Logf("synthetic change internal/config/inspect.go, advisory FULL: %v", candidates)
	}
}
