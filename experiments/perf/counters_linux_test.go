//go:build linux

package main

import (
	"os"
	"testing"
	"time"
)

func TestProcStat(t *testing.T) {
	got, err := parseCounters("12 (a ) b) S 4 5 6 7 8 9 10 11 12 13 41 9 16 17 18 19 20 21 22 23 123")
	if err != nil || got.cpu != time.Second/2 || got.resident != 123*int64(os.Getpagesize()) {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, bad := range []string{"12 (cmd) S", "12 (cmd) Z 4 5 6 7 8 9 10 11 12 13 41 9 16 17 18 19 20 21 22 23 0", "12 (cmd) S 4 5 6 7 8 9 10 11 12 13 x 9 16 17 18 19 20 21 22 23 123"} {
		if _, err := parseCounters(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
