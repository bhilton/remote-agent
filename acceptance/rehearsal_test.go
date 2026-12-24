//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
	"github.com/bhilton/remote-agent/client"
)

var (
	rehearsalInstance = flag.String("rehearsal-instance", "", "exclusively assigned disposable Lima instance")
	rehearsalBundle   = flag.String("rehearsal-bundle", "", "extracted Linux ARM64 bundle")
	rehearsalEvidence = flag.String("rehearsal-evidence", "", "new private journal outside checkout")
	guestName         = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	errAgentMismatch  = errors.New("agent certificate does not match assignment")
)

func pinAgent(cfg *tls.Config, leaf *x509.Certificate) string {
	verify := cfg.VerifyConnection
	want := sha256.Sum256(leaf.Raw)
	cfg.VerifyConnection = func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 {
			return errAgentMismatch
		}
		if err := verify(state); err != nil {
			return err
		}
		if sha256.Sum256(state.PeerCertificates[0].Raw) != want {
			return errAgentMismatch
		}
		return nil
	}
	return fmt.Sprintf("%x", want)
}

func validateRehearsal(instance, bundle, evidence string) error {
	if !guestName.MatchString(instance) || bundle == "" || evidence == "" {
		return errors.New("supply a valid instance, bundle and evidence file together")
	}
	root, err := os.Stat(contractRoot)
	if err != nil {
		return err
	}
	parent, _ := filepath.Split(evidence)
	if parent == "" {
		parent = "."
	}
	dir, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	// Symlink resolution can preserve alternate spellings on case-insensitive
	// volumes. Check directory identity all the way to the volume root.
	for {
		info, err := os.Stat(abs)
		if err != nil {
			return err
		}
		if os.SameFile(root, info) {
			return errors.New("journal must be outside checkout")
		}
		next := filepath.Dir(abs)
		if next == abs {
			return nil
		}
		abs = next
	}
}

// TestRebootRehearsal runs only the preparation and normal completion path.
func TestRebootRehearsal(t *testing.T) {
	covers(t, "QA-1", "PLAT-1", "SEC-8", "ADR 0047")
	runAssignedGuest(t, "rehearsal-instance")
}

// TestUbuntuReboot forces one restart of an explicitly assigned disposable guest.
func TestUbuntuReboot(t *testing.T) {
	covers(t, "QA-1", "PLAT-1", "REL-2", "SEC-8", "ADR 0047")
	runAssignedGuest(t, "force-restart-instance")
}

// TestUbuntuGracefulReboot measures settlement after an orderly guest shutdown.
func TestUbuntuGracefulReboot(t *testing.T) {
	covers(t, "QA-1", "PLAT-1", "REL-2", "SEC-8", "ADR 0047")
	runAssignedGuest(t, "graceful-reboot-instance")
}

// TestUbuntuServiceBoot checks unattended startup of the enabled shipped
// service after one orderly reboot of a disposable Ubuntu ARM64 guest.
func TestUbuntuServiceBoot(t *testing.T) {
	covers(t, "REL-3", "OPS-1", "PROC-2", "REL-2", "QA-1", "PLAT-1", "SEC-8", "ADR 0048", "ADR 0049", "ADR 0027")
	runAssignedGuest(t, "service-boot-instance")
}

// TestUbuntuNonReturn leaves the explicitly assigned disposable guest offline.
func TestUbuntuNonReturn(t *testing.T) {
	covers(t, "QA-1", "PLAT-1", "ADR 0022", "ADR 0047")
	runAssignedGuest(t, "force-stop-instance")
}

var (
	serviceBootInstance = flag.String("service-boot-instance", "", "exclusive disposable Lima guest to enable a service on and reboot")
	stopInstance        = flag.String("force-stop-instance", "", "exclusive disposable Lima guest to forcibly stop and leave offline")
	gracefulInstance    = flag.String("graceful-reboot-instance", "", "exclusive disposable Lima guest to reboot with systemctl")
	forceInstance       = flag.String("force-restart-instance", "", "exclusive disposable Lima guest to forcibly restart")
	rebootBundle        = flag.String("reboot-bundle", "", "extracted Linux ARM64 bundle")
	rebootEvidence      = flag.String("reboot-evidence", "", "new private journal outside checkout")
)

func guestOptIn(flags *flag.FlagSet, action string) (bool, error) {
	var selected string
	var targets, rehearsal, reboot, rescue int
	var storage, enabled bool
	var substitute, cache string
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "force-stop-instance", "rehearsal-instance", "force-restart-instance", "graceful-reboot-instance", "service-boot-instance", "rescue-instance":
			targets++
			selected = f.Name
		case "rescue-normal", "rescue-cache":
			rescue++
			if f.Name == "rescue-cache" {
				cache = f.Value.String()
			}
		case "storage-faults":
			storage = true
			enabled = f.Value.String() == "true"
		case "rescue-substitute":
			storage = true
			substitute = f.Value.String()
		case "rehearsal-bundle", "rehearsal-evidence":
			rehearsal++
		case "reboot-bundle", "reboot-evidence":
			reboot++
		}
	})
	if !storage && targets+rehearsal+reboot+rescue == 0 {
		return false, nil
	}
	if rescue != 0 || selected == "rescue-instance" {
		if rescue != 2 || selected != "rescue-instance" || targets != 1 {
			return false, errors.New("supply rescue-normal, rescue-instance and rescue-cache together without another guest case")
		}
	}
	if targets != 1 || rehearsal+reboot != 2 || (selected == "rehearsal-instance" && rehearsal != 2) || (selected != "rehearsal-instance" && reboot != 2) {
		return false, errors.New("supply one instance flag and its matching bundle and evidence flags")
	}
	if storage {
		if selected != "rescue-instance" || !enabled || !guestName.MatchString(substitute) || !guestName.MatchString(cache) || substitute == cache {
			return false, errors.New("storage faults require the rescue flags, -storage-faults=true and a distinct rescue-substitute disk")
		}
		selected = "storage-faults"
	}
	return action == selected, nil
}

func runAssignedGuest(t *testing.T, action string) {
	t.Helper()
	if enabled, err := guestOptIn(flag.CommandLine, action); err != nil {
		t.Fatal(err)
	} else if !enabled {
		t.Skip("no assigned guest for this case")
	}
	instance, bundle, evidence := *rehearsalInstance, *rehearsalBundle, *rehearsalEvidence
	if action != "rehearsal-instance" {
		instance, bundle, evidence = *forceInstance, *rebootBundle, *rebootEvidence
		if action == "graceful-reboot-instance" {
			instance = *gracefulInstance
		} else if action == "service-boot-instance" {
			instance = *serviceBootInstance
		} else if action == "force-stop-instance" {
			instance = *stopInstance
		}
	}
	if err := validateRehearsal(instance, bundle, evidence); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(caseContext(t), startup.or(time.Minute))
	defer cancel()
	s := provision(t)
	d, err := prepareDelivery(ctx, bundle, s)
	if err != nil {
		t.Fatal(err)
	}
	r := newRehearsal(t, s, instance)
	r.lifetime = helperLimit.or(5 * time.Minute)
	if action != "rehearsal-instance" {
		r.realGuest = true
		r.lifetime = helperLimit.or(10 * time.Minute)
		r.recovery = recoveryLimit.or(5 * time.Minute)
		if action == "service-boot-instance" {
			r.enableGraceful()
			r.bootUnit, err = shippedBootUnit(bundle)
			if err != nil {
				t.Fatal(err)
			}
		} else if action == "graceful-reboot-instance" {
			r.enableGraceful()
		} else {
			r.nonReturn = action == "force-stop-instance"
			r.requestReboot = r.forceAction
		}
		r.result.evidence = evidence
	}
	r.file, err = os.OpenFile(evidence, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	cleanup, stop := cleanupContext(t)
	defer stop()
	err = r.runGuest(ctx, caseContext(t), cleanup, d)
	if r.nonReturn {
		t.Logf("%s: non-return controller %s, REL-2 inconclusive, process %s", evidence, r.result.classification, r.result.process)
	}
	if r.graceful {
		t.Logf("%s: orderly reboot measurement %s, verdict %s (identity %s, process %s, reason %s)", evidence, r.measurement, r.result.classification, r.result.identity, r.result.process, r.result.reason)
	}
	if err != nil {
		t.Fatalf("%s: %v", evidence, err)
	}
}

type rehearsal struct {
	*rebootRun
	bootUnit                                    []byte
	nonReturn                                   bool
	status                                      func(context.Context) (string, error)
	realGuest                                   bool
	observedProcess                             bool
	probeUS                                     uint64
	measurement                                 string
	lifetime                                    time.Duration
	dir, unit, fingerprint                      string
	invocation, marker, kernel                  string
	commandDone                                 <-chan error
	cancelRecovery                              context.CancelFunc
	disrupted, confirmed                        bool
	pid                                         int
	created, launched, releaseNeeded, untrusted bool
	ssh                                         func(context.Context, string, io.Reader) (string, error)
	forward                                     func(context.Context, string) (func() error, error)
}

func newRehearsal(t *testing.T, s *tlsSetup, instance string) *rehearsal {
	token := rand.Text()
	dir := "/var/tmp/rehearsal-" + token
	r := &rehearsal{rebootRun: &rebootRun{start: time.Now()}, dir: dir, unit: "rehearsal-" + token + ".service"}
	r.tls = s.config(t)
	r.fingerprint = pinAgent(r.tls, s.agent.Cert)
	r.target = instance
	r.request = requestLimit.or(10 * time.Second)
	r.workload.RequestID = token
	r.result = rebootResult{classification: "infrastructure_error", identity: "unverified", process: "unverified", reason: "unverified"}
	return r
}

func (r *rehearsal) runGuest(setup, ctx, cleanup context.Context, d *delivery) (err error) {
	defer func() {
		if r.requestReboot != nil {
			err = r.finishGuest(err)
			return
		}
		r.record("result", map[string]any{"rehearsal_passed": err == nil && r.result.evidenceErr == nil, "error": diagnostic(err)})
		err = errors.Join(err, r.result.evidenceErr, r.file.Close())
	}()
	// macOS temp paths can exceed the Unix socket address limit.
	private, err := os.MkdirTemp("/tmp", "ra-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(private)) }()
	r.socket = filepath.Join(private, "api")
	vm := &limavm.Guest{Name: r.target}
	g, err := vm.Inspect(setup)
	if err != nil {
		return err
	}
	key, err := vm.Pin(g, private)
	if err != nil {
		return err
	}
	if !r.record("assignment", map[string]any{"target": r.target, "key": key, "port": g.SSHLocalPort, "agent_sha256": r.fingerprint}) {
		return r.result.evidenceErr
	}
	r.status = vm.Status
	r.ssh = func(ctx context.Context, script string, input io.Reader) (string, error) {
		g, err := vm.Inspect(ctx)
		if err != nil {
			return "", err
		}
		return vm.SSH(ctx, g, script, input)
	}
	r.forward = func(ctx context.Context, address string) (func() error, error) {
		return vm.Forward(ctx, r.socket, address, r.request)
	}
	if r.bootUnit != nil {
		return r.serviceBoot(setup, ctx, cleanup, d)
	}
	return r.exercise(setup, ctx, cleanup, d)
}

func matchesGuestAgent(agent *client.AgentInfo, listen ListenFile) bool {
	return agent != nil && agent.OS == "linux" && agent.Arch == "arm64" && !agent.DeveloperMode && agent.StartedAt.Equal(listen.StartedAt)
}

// Readiness applies only to fresh commands. A degraded replacement can
// still report the boot identity and the outcome of earlier work.
func guestReady(agent *client.AgentInfo) bool {
	return readyForWork(agent, client.ContainmentCgroup)
}

func (r *rehearsal) exercise(setup, ctx, cleanup context.Context, d *delivery) (err error) {
	fields := map[string]any{"case": "pre-reboot rehearsal", "revision": d.revision, "sha256": d.sums, "directory": r.dir, "unit": r.unit, "request_id": r.workload.RequestID, "expected": "exited 6"}
	if r.requestReboot != nil {
		r.marker = rand.Text()
		fields["case"], fields["simulated"], fields["target"] = "full reboot", !r.realGuest, r.target
		fields["expected"] = "finished, interrupted, boot ID changed when available"
		if r.graceful {
			fields["expected"] = "finished, interrupted or exited with code 143 or 137 and no interruption reason, boot ID changed when available, orderly shutdown confirmed"
			fields["case"] = "orderly reboot"
		}
		if r.nonReturn {
			fields["case"] = "guest non-return"
			fields["expected"] = "repeated Stopped observations through recovery expiry, no observed return"
		}
		fields["marker"], fields["helper_timeout"] = r.marker, r.lifetime.String()
	}
	r.workload.Argv = helperSteps(r.dir+"/testprog", allowance(r.lifetime), "listen:"+r.dir+"/listen", "await:"+r.dir+"/release", "exit:6")
	if !r.record("case", fields) {
		return r.result.evidenceErr
	}
	defer func() {
		end, cancel := context.WithTimeout(cleanup, shutdown.or(15*time.Second))
		defer cancel()
		err = errors.Join(err, r.clean(end, err == nil), r.result.evidenceErr)
	}()
	listen, err := r.launch(setup, d)
	if err != nil {
		return err
	}
	stop, err := r.forward(ctx, listen.Address)
	if err != nil {
		r.untrusted = errors.Is(err, limavm.ErrTrust)
		return err
	}
	defer func() {
		if stop == nil {
			return
		}
		e := stop()
		r.untrusted = r.untrusted || errors.Is(e, limavm.ErrTrust)
		err = errors.Join(err, e)
	}()
	r.url = "https://" + listen.Address
	r.api, err = r.newClient()
	if err != nil {
		return err
	}
	// A lost reply alone cannot establish an environmental failure.
	r.result.classification = "inconclusive"
	agent := r.initialAgent(ctx)
	if agent == nil {
		return errors.New("initial agent unavailable")
	}
	if !matchesGuestAgent(agent, listen) {
		r.result.classification = "infrastructure_error"
		return errors.New("initial agent mismatched")
	}
	if !guestReady(agent) {
		r.result.classification = "infrastructure_error"
		return errors.New("initial agent unavailable for new commands")
	}
	// Even a lost POST reply can leave a runner waiting for the gate.
	r.releaseNeeded = true
	until := time.Now().Add(r.lifetime)
	id := r.startWork(ctx, agent.InstanceID)
	if id == "" {
		return errors.New("running workload not established")
	}
	if r.requestReboot != nil {
		r.result.classification = "infrastructure_error"
		// Retire the original forward before the final independent probe.
		err = stop()
		stop = nil
		if err != nil {
			r.untrusted = errors.Is(err, limavm.ErrTrust)
			return err
		}
	}
	probe := limavm.Probe(r.dir, r.request) + "\n" + r.checkUnit()
	observation := map[string]any{"listener": r.dir + "/listen", "invocation": r.invocation, "pid": r.pid}
	if r.graceful {
		err = r.orderlyProbe(ctx, probe, observation)
	} else {
		_, err = r.command(ctx, probe, nil)
	}
	if err != nil {
		return err
	}
	if !r.record("probe", observation) {
		return r.result.evidenceErr
	}
	if r.requestReboot != nil {
		return r.restart(ctx, until, d, agent, id)
	}
	if err = r.release(ctx); err != nil {
		return err
	}
	return r.wait(ctx, id)
}

func (r *rehearsal) wait(ctx context.Context, id string) error {
	w := observe(ctx, time.Now(), *processLimit, processTimeout)
	defer w.cancel()
	for w.next() {
		before := time.Now()
		p, ok := rebootRead(w.ctx, r.rebootRun, "wait", false, func(ctx context.Context) (*client.Process, error) {
			return r.api.Process(ctx, id, client.ProcessOptions{Wait: true, WaitTimeout: time.Second})
		})
		if !ok {
			return errors.New("wait failed")
		}
		if !r.record("outcome", map[string]any{"process_id": p.ID, "request_id": p.RequestID, "state": p.State, "outcome": p.Outcome, "exit_code": p.ExitCode}) {
			return r.result.evidenceErr
		}
		if p.ID != id || p.RequestID != r.workload.RequestID {
			return errors.New("wait identity changed")
		}
		if p.State == client.StateRunning {
			// Only a real long poll has already paced the next request.
			w.longPoll = time.Since(before) >= time.Second
			continue
		}
		if p.State != client.StateFinished || p.FinishedAt == nil || p.Outcome != client.OutcomeExited || p.ExitCode == nil || *p.ExitCode != 6 {
			return errors.New("expected normal exit with code 6")
		}
		return nil
	}
	return fmt.Errorf("wait expired: %s", w)
}
