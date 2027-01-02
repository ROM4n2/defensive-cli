package run

import (
	"runtime"
	"testing"
)

var runTestSlots = make(chan struct{}, runTestParallelLimit())

func runTestParallelLimit() int {
	n := runtime.GOMAXPROCS(0)
	if n < 2 {
		return 2
	}
	if n > 6 {
		return 6
	}
	return n
}

func runTestParallel(t *testing.T) {
	t.Helper()
	t.Parallel()
	runTestSlots <- struct{}{}
	t.Cleanup(func() { <-runTestSlots })
}
