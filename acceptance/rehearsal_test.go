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
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
	"github.com/bhilton/remote-agent/client"
)

var (
	rehearsalInstance = flag.String("rehearsal-instance", "", "exclusively assigned disposable Lima instance")
	rehearsalBundle   = flag.String("rehearsal-bundle", "", "extracted Linux ARM64 bundle")
	rehearsalEvidence = flag.String("rehearsal-evidence", "", "new private journal outside checkout")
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
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`).MatchString(instance) || bundle == "" || evidence == "" {
		return errors.New("supply -rehearsal-instance, -rehearsal-bundle and -rehearsal-evidence together")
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
	supplied := false
	flag.Visit(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, "rehearsal-") {
			supplied = true
		}
	})
	if !supplied {
		t.Skip("no assigned rehearsal guest")
	}
	if err := validateRehearsal(*rehearsalInstance, *rehearsalBundle, *rehearsalEvidence); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(caseContext(t), startup.or(time.Minute))
	defer cancel()
	s := provision(t)
	d, err := prepareDelivery(ctx, *rehearsalBundle, s)
	if err != nil {
		t.Fatal(err)
	}
	r := newRehearsal(t, s, *rehearsalInstance)
	r.file, err = os.OpenFile(*rehearsalEvidence, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	cleanup, stop := cleanupContext(t)
	defer stop()
	if err := r.runGuest(ctx, caseContext(t), cleanup, d); err != nil {
		t.Fatalf("%s: %v", *rehearsalEvidence, err)
	}
}

type rehearsal struct {
	*rebootRun
	dir, unit, fingerprint                      string
	invocation                                  string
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
	r.workload = client.StartRequest{RequestID: token, Argv: helperSteps(dir+"/testprog", allowance(helperLimit.or(5*time.Minute)), "listen:"+dir+"/listen", "await:"+dir+"/release", "exit:6")}
	return r
}

func (r *rehearsal) runGuest(setup, ctx, cleanup context.Context, d *delivery) (err error) {
	defer func() {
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
	return r.exercise(setup, ctx, cleanup, d)
}

func (r *rehearsal) exercise(setup, ctx, cleanup context.Context, d *delivery) (err error) {
	if !r.record("case", map[string]any{"case": "pre-reboot rehearsal", "revision": d.revision, "sha256": d.sums, "directory": r.dir, "unit": r.unit, "request_id": r.workload.RequestID, "expected": "exited 6"}) {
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
		e := stop()
		r.untrusted = r.untrusted || errors.Is(e, limavm.ErrTrust)
		err = errors.Join(err, e)
	}()
	r.url = "https://" + listen.Address
	r.api, err = r.newClient()
	if err != nil {
		return err
	}
	agent := r.initialAgent(ctx)
	if agent == nil || agent.OS != "linux" || agent.Arch != "arm64" || agent.DeveloperMode || !agent.StartedAt.Equal(listen.StartedAt) {
		return errors.New("initial agent missing or mismatched")
	}
	// Even a lost POST reply can leave a runner waiting for the gate.
	r.releaseNeeded = true
	id := r.startWork(ctx)
	if id == "" {
		return errors.New("running workload not established")
	}
	if _, err = r.command(ctx, limavm.Probe(r.dir, r.request)+"\n"+r.checkUnit(), nil); err != nil {
		return err
	}
	if !r.record("probe", map[string]any{"listener": r.dir + "/listen", "invocation": r.invocation, "pid": r.pid}) {
		return r.result.evidenceErr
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
