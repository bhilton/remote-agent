//go:build !linux && !windows

package main

import "errors"

func readCounters(pid int) (counters, error) {
	return counters{}, errors.New("resource measurements require Linux or Windows, use -commands-only")
}
