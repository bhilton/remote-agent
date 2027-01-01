package main

import (
	"testing"
	"time"
)

func TestStopReason(t *testing.T) {
	deadline := time.Now()
	for _, mode := range []string{"timeout", "duration"} {
		for _, tc := range []struct {
			at   time.Time
			live bool
			want string
		}{
			{deadline.Add(-1), false, "exit"},
			{deadline, false, "uncertain"},
			{deadline.Add(1), false, "uncertain"},
			{deadline.Add(1), true, mode},
		} {
			if got := stopReason(mode, deadline, tc.at, tc.live); got != tc.want {
				t.Errorf("%s, offset %s, live %t: got %q, want %q", mode, tc.at.Sub(deadline), tc.live, got, tc.want)
			}
		}
	}
}
