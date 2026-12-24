//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

// TestRescueHostDisk requires explicit ownership and formatting evidence.
func TestRescueHostDisk(t *testing.T) {
	covers(t, "OPS-4", "QA-1", "ADR 0047")
	const free = `{"name":"cache","instance":"","instanceDir":""}`
	const owned = `{"name":"cache","instance":"normal","instanceDir":"root"}`
	for _, tc := range []struct {
		data, name, dir string
		ok              bool
	}{
		{free, "", "", true},
		{owned, "normal", "root", true},
		{owned, "", "", false},
		{owned, "normal", "other", false},
		{free, "normal", "root", false},
		{`{"name":"cache"}`, "", "", false},
		{free + "\n" + free, "", "", false},
		{"", "", "", false},
	} {
		if err := checkCacheOwner(tc.data, "cache", tc.name, tc.dir); (err == nil) != tc.ok {
			t.Errorf("inventory %+v: %v", tc, err)
		}
	}
	for data, ok := range map[string]bool{
		`[{"name":"cache","format":false}]`:                  true,
		`[{"name":"cache","format":true}]`:                   false,
		`[{"name":"cache"}]`:                                 false,
		`[{"name":"other","format":false}]`:                  false,
		`[{"name":"cache","format":false},{"name":"other"}]`: false,
	} {
		var g limavm.Instance
		if err := json.Unmarshal([]byte(`{"additionalDisks":`+data+"}"), &g); err != nil {
			t.Fatal(err)
		}
		if err := checkRescueDisk(g, "cache"); (err == nil) != ok {
			t.Errorf("assignment %s: %v", data, err)
		}
	}
}

// TestRescueHostHandoff checks that a failed observation or uncertain action
// ends the sequence before any further operation on a guest.
func TestRescueHostHandoff(t *testing.T) {
	covers(t, "PLAT-4", "QA-1", "ADR 0047")
	for _, tc := range []struct{ fail, want string }{
		{"", "start work stop"},
		{"source running", ""},
		{"deadline", ""},
		{"journal", ""},
		{"start", "start"},
		{"unexpected guest", "start"},
		{"ssh trust", "start work"},
		{"ownership lost", "start work"},
		{"stop", "start work stop"},
		{"reservation retained", "start work stop"},
	} {
		t.Run(tc.fail, func(t *testing.T) {
			r := &rescueRun{rehearsal: &rehearsal{rebootRun: testJournal(t)}}
			r.target = "rescue"

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.fail == "deadline" {
				cancel()
			}
			if tc.fail == "journal" {
				r.file.Close()
			}
			var actions []string
			checks := 0
			check := func(_ context.Context, active string) error {
				if checks >= 4 || active != []string{"", "rescue", "rescue", ""}[checks] {
					t.Fatalf("check %d: unexpected active guest %q", checks, active)
				}
				failure := []string{"source running", "unexpected guest", "ownership lost", "reservation retained"}[checks]
				checks++
				if failure == tc.fail {
					return errors.New(failure)
				}
				return nil
			}
			act := func(_ context.Context, action, name string) error {
				if name != r.target {
					t.Fatal(name)
				}
				actions = append(actions, action)
				if tc.fail == action {
					return errors.New("reply lost")
				}
				return nil
			}
			err := r.handoff(ctx, check, act, func() error {
				actions = append(actions, "work")
				if tc.fail == "ssh trust" {
					return limavm.ErrTrust
				}
				return nil
			})
			err = r.finishRescue(err)
			want := "infrastructure_error"
			switch tc.fail {
			case "":
				want = "passed"
			case "deadline", "start", "stop":
				want = "inconclusive"
			}
			if r.result.classification != want {
				t.Fatalf("got %s, want %s", r.result.classification, want)
			}
			if (err == nil) != (tc.fail == "") || strings.Join(actions, " ") != tc.want || err == nil && checks != 4 {
				t.Fatalf("actions %v, checks %d, error %v", actions, checks, err)
			}
		})
	}
}
