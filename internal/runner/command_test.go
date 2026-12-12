package runner

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

// The request's variables come out in the same order every time. With the
// order of the map, the command could get a different one of "PATH" and
// "Path" on Windows from one start to the next.
func TestEnvironmentIsSortedByName(t *testing.T) {
	variables := map[string]string{}
	for i := range 20 {
		variables[fmt.Sprintf("VAR_%02d", 19-i)] = "x"
	}
	first := environment(variables)
	if !slices.IsSorted(first) {
		t.Fatalf("entries %q are not sorted", first)
	}
	for range 50 {
		if got := environment(variables); !reflect.DeepEqual(got, first) {
			t.Fatalf("entries came out as %q and as %q", first, got)
		}
	}
}
