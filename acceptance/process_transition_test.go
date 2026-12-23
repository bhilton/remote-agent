package acceptance

import (
	"maps"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// TestProcessTransition checks both ways a controller can lose a submission:
// the command finished without a reply, or the request never arrived.
func TestProcessTransition(t *testing.T) {
	covers(t, "OPS-8", "PROC-2", "REL-4", "SEC-5", "SEC-6", "PLAT-4", "ADR 0053")
	// Run serially so other cases cannot claim the port between agents.
	for _, tc := range []struct {
		name                    string
		mode                    string
		separate, newLeaf, live bool
	}{
		{name: "restart", mode: client.BootModeNormal},
		{name: "recovery-retained", mode: client.BootModeRecovery},
		{name: "recovery-independent", mode: client.BootModeRecovery, separate: true},
		{name: "replacement-same-key", mode: client.BootModeNormal, separate: true},
		{name: "replacement-new-key", mode: client.BootModeNormal, separate: true, newLeaf: true},
		{name: "renewal", mode: client.BootModeNormal, newLeaf: true, live: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := provision(t)
			cfg := s.config(t)
			settings := append(s.settings(), portableContainment)
			a := startWithCredentials(t, cfg, append(settings, withSetting("boot_mode", client.BootModeNormal))...)
			before := inspectTransition(t, a, s.agent, client.BootModeNormal)

			// Each agent sees only its own records. External markers count
			// executions even when the replacement starts with empty state.
			marks := t.TempDir()
			command := func(instance, id string) client.StartRequest {
				path := filepath.Join(marks, id)
				writeLocal(t, path, "")
				return client.StartRequest{ExpectedInstanceID: instance, RequestID: id, Argv: steps("mark:"+path, "exit:0")}
			}
			accepted := command(before.InstanceID, "accepted")
			unsent := command(before.InstanceID, "unsent")
			original := startProcess(t, a, accepted)
			requireExited(t, waitFinished(t, a, original.ID), 0)
			requireLocal(t, filepath.Join(marks, "accepted"), "run\n")

			if !tc.live {
				a.Stop()
			}
			if tc.newLeaf {
				originalLeaf := s.agent
				s.issueAgent(t)
				if s.agent.Cert.Equal(originalLeaf.Cert) {
					t.Fatal("server certificate did not change")
				}
			}
			b := a
			if !tc.live {
				opts := append(settings, withSetting("listen", a.Listen.Address), withSetting("boot_mode", tc.mode))
				if tc.separate {
					opts = append(opts, withSetting("state_dir", "other"))
				}
				b = startWithCredentials(t, cfg, opts...)
			}
			after := inspectTransition(t, b, s.agent, tc.mode)
			if b.BaseURL != a.BaseURL || (b.StateDir != a.StateDir) != tc.separate ||
				(before.InstanceID == after.InstanceID) != tc.live || after.BootID != before.BootID {
				t.Fatalf("unexpected transition from %s %s %+v to %s %s %+v", a.BaseURL, a.StateDir, before, b.BaseURL, b.StateDir, after)
			}

			want := map[string]string{}
			if tc.separate {
				requireInstanceRefusal(t, b, accepted)
			} else {
				replay, created, err := b.Client.StartProcess(t.Context(), accepted, client.ProcessOptions{})
				if err != nil || created || replay.ID != original.ID || replay.RequestID != accepted.RequestID {
					t.Fatalf("expected replay of %s, got %+v (created %t, error %v)", original.ID, replay, created, err)
				}
				requireExited(t, replay, 0)
				want[accepted.RequestID] = original.ID
			}
			// Only a live renewal permits first execution of the unsent
			// command. Prove each replacement accepts newly authorized work.
			next := unsent
			if !tc.live {
				requireInstanceRefusal(t, b, unsent)
				requireLocal(t, filepath.Join(marks, "unsent"), "")
				next = command(after.InstanceID, "fresh")
			}
			started := startProcess(t, b, next)
			requireExited(t, waitFinished(t, b, started.ID), 0)
			want[next.RequestID] = started.ID
			requireTransitionProcesses(t, b, want)
			requireLocal(t, filepath.Join(marks, "accepted"), "run\n")
			requireLocal(t, filepath.Join(marks, next.RequestID), "run\n")
			if !tc.live {
				requireLocal(t, filepath.Join(marks, "unsent"), "")
			}
		})
	}
}

func inspectTransition(t *testing.T, a *Agent, leaf *certificate, mode string) *client.AgentInfo {
	t.Helper()
	// Check the command transport itself. An idle connection authenticated
	// before renewal could bypass the handshake with the replacement key.
	a.HTTP.CloseIdleConnections()
	state, instance := checkConnection(t, a.HTTP, a.BaseURL, true)
	if !state.PeerCertificates[0].Equal(leaf.Cert) {
		t.Fatal("unexpected server certificate")
	}
	info, err := a.Client.Agent(t.Context())
	if err != nil || info.BootMode != mode || info.InstanceID != instance || instance == "" {
		t.Fatalf("expected %s instance %q, got %+v (%v)", mode, instance, info, err)
	}
	return info
}

func requireInstanceRefusal(t *testing.T, a *Agent, request client.StartRequest) {
	t.Helper()
	_, _, err := a.Client.StartProcess(t.Context(), request, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusConflict, "agent_instance_changed")
}

func requireTransitionProcesses(t *testing.T, a *Agent, want map[string]string) {
	t.Helper()
	all, err := a.Client.Processes(t.Context(), client.ProcessFilter{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for i := range all {
		requireExited(t, &all[i], 0)
		got[all[i].RequestID] = all[i].ID
	}
	if len(all) != len(want) || !maps.Equal(got, want) {
		t.Fatalf("got %d processes with IDs %v, want %v", len(all), got, want)
	}
}
