//go:build linux

package runner

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// BenchmarkGroupMembers isolates the scan at command exit. Use 100x for
// PERF-1. The benchmark process itself must be visible in its group.
func BenchmarkGroupMembers(b *testing.B) {
	group := unix.Getpgrp()
	scan := func() time.Duration {
		start := time.Now()
		n, err := groupMembers(group)
		elapsed := time.Since(start)
		if err != nil || n < 1 {
			b.Fatalf("found %d group members: %v", n, err)
		}
		return elapsed
	}
	for range 5 {
		scan()
	}
	var result struct {
		VisibleBefore, VisibleAfter int
		ScanMS                      []float64
	}
	result.VisibleBefore = visibleProcesses(b)
	for b.Loop() {
		result.ScanMS = append(result.ScanMS, float64(scan())/float64(time.Millisecond))
	}
	result.VisibleAfter = visibleProcesses(b)
	data, err := json.Marshal(result)
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("%s", data)
	v := result.ScanMS
	slices.Sort(v)
	n := len(v)
	b.ReportMetric((v[(n-1)/2]+v[n/2])/2, "median-ms")
	b.ReportMetric(v[(95*n-1)/100], "p95-ms")
	b.ReportMetric(v[n-1], "max-ms")
}

func visibleProcesses(b *testing.B) int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		b.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err == nil {
			count++
		}
	}
	return count
}
