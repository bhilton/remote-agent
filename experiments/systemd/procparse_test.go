package main

import (
	"syscall"
	"testing"
)

// The experiment decides whether a process survived by the fields it reads
// here. A field taken from the wrong place would not fail anything: it
// would put a wrong word into the report.

func TestParseStatCountsFromTheEndOfTheProgramName(t *testing.T) {
	// A program may call itself anything, including text that looks like
	// the fields that follow its name.
	const stat = "4242 (odd) name (x) S 1 9) S 77 4242 4242 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 987654 1000000 200 18446744073709551615 1 1 0 0 0 0 0 0 0 0 0 0 17 3 0 0 0 0 0"
	got, err := parseStat(stat)
	if err != nil {
		t.Fatal(err)
	}
	want := procStat{State: 'S', Parent: 77, StartTime: 987654}
	if got != want {
		t.Errorf("parseStat = %+v, want %+v", got, want)
	}
}

func TestParseStatRefusesWhatItCannotRead(t *testing.T) {
	for _, stat := range []string{"", "1 sleep S 1", "1 (sleep) S 1 2 3"} {
		if _, err := parseStat(stat); err == nil {
			t.Errorf("parseStat(%q) gave no error", stat)
		}
	}
}

func TestParseCgroupReadsTheUnifiedHierarchy(t *testing.T) {
	// A machine with both hierarchies lists the old ones first.
	const content = "1:name=systemd:/ignored\n0::/system.slice/example.service\n"
	got, err := parseCgroup(content)
	if err != nil {
		t.Fatal(err)
	}
	if got != "/system.slice/example.service" {
		t.Errorf("parseCgroup = %q", got)
	}
	if _, err := parseCgroup("1:name=systemd:/only-the-old-kind\n"); err == nil {
		t.Error("a file without the unified hierarchy gave no error")
	}
}

func TestIgnoredSignals(t *testing.T) {
	// The mask of a program that ignores the termination signal and the
	// hang-up, as /proc shows it.
	const status = "Name:\tsleep\nSigBlk:\t0000000000000000\nSigIgn:\t0000000000004001\nSigCgt:\t0000000000000000\n"
	mask, err := parseIgnoredSignals(status)
	if err != nil {
		t.Fatal(err)
	}
	if !ignores(mask, int(syscall.SIGTERM)) || !ignores(mask, int(syscall.SIGHUP)) {
		t.Errorf("mask %x: SIGTERM and SIGHUP should count as ignored", mask)
	}
	if ignores(mask, int(syscall.SIGINT)) {
		t.Errorf("mask %x: SIGINT should not count as ignored", mask)
	}
	if _, err := parseIgnoredSignals("Name:\tsleep\n"); err == nil {
		t.Error("a status without SigIgn gave no error")
	}
}

func TestParsePropertiesKeepsEqualsSignsInValues(t *testing.T) {
	got := parseProperties("ActiveState=active\nExecStart={ path=/bin/true ; argv[]=/bin/true }\nMainPID=12\n")
	if got["ActiveState"] != "active" || got["MainPID"] != "12" {
		t.Errorf("parseProperties = %v", got)
	}
	if got["ExecStart"] != "{ path=/bin/true ; argv[]=/bin/true }" {
		t.Errorf("ExecStart = %q", got["ExecStart"])
	}
}
