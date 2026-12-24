//go:build !acceptance_bundle

package acceptance

import (
	"encoding/json"
	"flag"
	"testing"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

// TestStorageAssignments requires both disks to follow the same guest.
func TestStorageAssignments(t *testing.T) {
	covers(t, "OPS-4", "QA-1", "ADR 0047")
	r := &rescueRun{disk: "cache", substitute: "spare"}
	const cache = `{"name":"cache","format":false}`
	const spare = `{"name":"spare","format":false}`
	for disks, ok := range map[string]bool{
		cache + "," + spare:         true,
		spare + "," + cache:         true,
		cache:                       false,
		cache + "," + cache:         false,
		cache + `,{"name":"spare"}`: false,
		cache + `,{"name":"spare","format":true}`:                false,
		cache + "," + spare + `,{"name":"other","format":false}`: false,
	} {
		var g limavm.Instance
		if err := json.Unmarshal([]byte(`{"additionalDisks":[`+disks+`]}`), &g); err != nil {
			t.Fatal(err)
		}
		if err := checkRescueDisk(g, r.disks()...); (err == nil) != ok {
			t.Errorf("assignment %s: %v", disks, err)
		}
	}
	const active = `{"name":"cache","instance":"normal","instanceDir":"root"}`
	const held = `{"name":"spare","instance":"normal","instanceDir":"root"}`
	const free = `{"name":"cache","instance":"","instanceDir":""}`
	const released = `{"name":"spare","instance":"","instanceDir":""}`
	for _, tc := range []struct {
		inventory, guest, dir string
		ok                    bool
	}{
		{active + "\n" + held, "normal", "root", true},
		{active + "\n" + released, "normal", "root", false},
		{active, "normal", "root", false},
		{free + "\n" + released, "", "", true},
		{free + "\n" + held, "", "", false},
		{active + "\n" + released, "", "", false},
	} {
		if err := r.checkDiskOwners(tc.inventory, tc.guest, tc.dir); (err == nil) != tc.ok {
			t.Errorf("inventory %+v: %v", tc, err)
		}
	}
}

// TestStorageOptIn protects healthy recovery invocations from storage changes.
func TestStorageOptIn(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	base := []string{"-rescue-instance=recovery", "-rescue-normal=normal", "-reboot-evidence=file", "-reboot-bundle=bundle"}
	const cache, faults, spare = "-rescue-cache=cache", "-storage-faults", "-rescue-substitute=spare"
	for _, tc := range []struct {
		switches []string
		want     string
	}{
		{[]string{cache}, "rescue-instance"},
		{[]string{cache, faults, spare}, "storage-faults"},
		{[]string{cache, faults}, ""},
		{[]string{cache, spare}, ""},
		{[]string{cache, "-storage-faults=false", spare}, ""},
		{[]string{cache, faults, "-rescue-substitute=cache"}, ""},
		{[]string{cache, faults, "-rescue-substitute="}, ""},
		{[]string{faults, spare}, ""},
		{[]string{cache, faults, spare, "-force-stop-instance=other"}, ""},
		{[]string{cache, faults, spare, "-rehearsal-evidence=file"}, ""},
		{[]string{"-rescue-cache=-cache", faults, spare}, ""},
		{[]string{cache, faults, "-rescue-substitute=../spare"}, ""},
	} {
		f := flag.NewFlagSet("storage", flag.ContinueOnError)
		f.Bool("storage-faults", false, "")
		for _, name := range []string{"rescue-instance", "rescue-normal", "rescue-cache", "rescue-substitute", "reboot-evidence", "reboot-bundle", "force-stop-instance", "rehearsal-evidence"} {
			f.String(name, "", "")
		}
		if err := f.Parse(append(base, tc.switches...)); err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"rescue-instance", "storage-faults"} {
			enabled, err := guestOptIn(f, action)
			if enabled != (action == tc.want) || (err != nil) != (tc.want == "") {
				t.Errorf("switches %v action %s enabled %t error %v", tc.switches, action, enabled, err)
			}
		}
	}
}
