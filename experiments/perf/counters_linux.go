//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func readCounters(pid int) (counters, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return counters{}, err
	}
	return parseCounters(string(data))
}

func parseCounters(data string) (counters, error) {
	// The name may contain spaces and closing parentheses. Field 3
	// (state) follows the final one. CPU is fields 14-15 and RSS is 24.
	end := strings.LastIndexByte(data, ')')
	fields := strings.Fields(data[end+1:])
	if end < 0 || len(fields) < 22 || fields[0] == "Z" {
		return counters{}, errors.New("missing live process stat")
	}
	user, err := strconv.ParseUint(fields[11], 10, 64)
	if err != nil {
		return counters{}, err
	}
	system, err := strconv.ParseUint(fields[12], 10, 64)
	if err != nil {
		return counters{}, err
	}
	pages, err := strconv.ParseInt(fields[21], 10, 64)
	if err != nil {
		return counters{}, err
	}
	// Linux exports 100 user clock ticks per second on amd64 and arm64.
	return counters{time.Duration(user+system) * (time.Second / 100), pages * int64(unix.Getpagesize())}, nil
}
