package engine

import (
	"reflect"
	"testing"
)

func TestUncachedGoTestCommandPreservesUserFlags(t *testing.T) {
	for _, tt := range []struct {
		name    string
		argv    []string
		goflags string
		want    []string
	}{
		{"canonical", []string{"go", "test", "./..."}, "", []string{"go", "test", "-count=1", "./..."}},
		{"global dir", []string{"go", "-C", "module", "test", "-short", "./..."}, "", []string{"go", "-C", "module", "test", "-count=1", "-short", "./..."}},
		{"count argv", []string{"go", "test", "-count", "2", "-race", "./..."}, "", []string{"go", "test", "-count", "2", "-race", "./..."}},
		{"count env", []string{"go", "test", "./..."}, "-count=3 -short", []string{"go", "test", "./..."}},
		{"count test binary", []string{"go", "test", "./...", "-args", "-test.count=2"}, "", []string{"go", "test", "./...", "-args", "-test.count=2"}},
		{"non-test", []string{"go", "vet", "./..."}, "", []string{"go", "vet", "./..."}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := UncachedGoTestCommand(tt.argv, tt.goflags); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %q want %q", got, tt.want)
			}
		})
	}
}
