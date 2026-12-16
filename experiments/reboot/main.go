// Command reboot observes one forced restart of an exclusively assigned
// disposable Lima guest. See docs/experiments/2026-12-ubuntu-reboot.md.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	randv2 "math/rand/v2"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

type options struct {
	instance, helper, evidence  string
	request, recovery, lifetime time.Duration
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	var o options
	if len(args) == 0 || args[0] != "run" {
		return errors.New("expected run -instance NAME -helper FILE -evidence FILE")
	}
	f := flag.NewFlagSet("run", flag.ContinueOnError)
	f.StringVar(&o.instance, "instance", "", "exclusive disposable Lima guest to forcibly restart")
	f.StringVar(&o.helper, "helper", "", "Linux ARM64 testprog")
	f.StringVar(&o.evidence, "evidence", "", "new host journal")
	f.DurationVar(&o.request, "request-timeout", 10*time.Second, "limit per observation")
	f.DurationVar(&o.recovery, "recovery-timeout", 5*time.Minute, "shared restart and recovery allowance")
	f.DurationVar(&o.lifetime, "helper-timeout", 10*time.Minute, "guest helper gate allowance")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`).MatchString(o.instance) || o.helper == "" || o.evidence == "" {
		return errors.New("invalid instance, helper or evidence arguments")
	}
	if o.request <= 0 || o.request > 24*time.Hour || o.recovery <= 0 || o.lifetime <= o.recovery || o.lifetime > 24*time.Hour {
		return errors.New("use positive allowances up to 24h with helper timeout longer than recovery")
	}
	file, err := os.OpenFile(o.evidence, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	x := experiment{options: o, start: time.Now(), log: json.NewEncoder(file), marker: rand.Text()}
	err = x.execute()
	status := "passed"
	if err != nil {
		status = "infrastructure_error"
		if errors.Is(err, inconclusive) {
			status = "inconclusive"
		}
	}
	return errors.Join(err, x.record("result", fields{"status": status, "detail": fmt.Sprint(err)}), file.Close())
}

type fields map[string]any
type experiment struct {
	options
	start  time.Time
	marker string
	vm     limavm.Guest
	mu     sync.Mutex
	log    *json.Encoder
}

func (x *experiment) record(event string, data fields) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	data["event"] = event
	data["elapsed"] = time.Since(x.start).String()
	data["time"] = time.Now().UTC()
	return x.log.Encode(data)
}

func helperDigest(ctx context.Context, r io.Reader, size int64) (string, error) {
	digest := sha256.New()
	// A large sparse file can exhaust the setup deadline before SSH starts.
	buf := make([]byte, 64<<10)
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		chunk := buf[:min(size, int64(len(buf)))]
		if _, err := io.ReadFull(r, chunk); err != nil {
			return "", err
		}
		digest.Write(chunk)
		size -= int64(len(chunk))
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), nil
}

func (x *experiment) execute() error {
	if err := x.record("assignment", fields{
		"instance": x.instance, "marker": x.marker,
		"request_timeout": x.request.String(), "recovery_timeout": x.recovery.String(),
		"helper_timeout": x.lifetime.String(),
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), x.request)
	defer cancel()
	x.vm.Name = x.instance
	g, err := x.vm.Inspect(ctx)
	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "reboot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	fingerprint, err := x.vm.Pin(g, dir)
	if err != nil {
		return err
	}
	info, err := os.Stat(x.helper)
	if err != nil {
		return err
	}
	// A FIFO can block before the setup deadline can cancel SSH.
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("expected a nonempty regular helper file")
	}
	helper, err := os.Open(x.helper)
	if err != nil {
		return err
	}
	defer helper.Close()
	sum, err := helperDigest(ctx, helper, info.Size())
	if err != nil {
		return err
	}
	if _, err := helper.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := x.record("prepared", fields{"key": fingerprint, "helper_sha256": sum, "port": g.SSHLocalPort}); err != nil {
		return err
	}
	until := time.Now().Add(x.lifetime)
	old, err := x.vm.SSH(ctx, g, x.setup(sum), helper)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	if !limavm.ValidID.MatchString(old) {
		return fmt.Errorf("invalid initial boot ID %q", old)
	}
	if err := x.record("running", fields{"boot_id": old}); err != nil {
		return err
	}
	probe, stop := context.WithTimeout(context.Background(), x.request)
	defer stop()
	if _, err := x.vm.SSH(probe, g, limavm.Probe(x.path(), x.request), nil); err != nil {
		return fmt.Errorf("probe: %w", err)
	}
	if err := x.record("probe", fields{"listener": x.path() + "/listen"}); err != nil {
		return err
	}
	if time.Until(until) <= x.recovery {
		return errors.New("helper allowance no longer covers recovery")
	}
	return x.restart(old)
}

var inconclusive = errors.New("unconfirmed restart")

func (x *experiment) restart(old string) error {
	ctx, cancel := context.WithTimeout(context.Background(), x.recovery)
	defer cancel()
	if err := x.record("disruption_requested", fields{"action": "restart --force", "instance": x.instance}); err != nil {
		return err
	}
	cmd, out, diag := limavm.Command(ctx, "limactl", "restart", "--force", x.instance)
	launch := time.Since(x.start)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		writeErr := x.record("command", fields{
			"launch_elapsed": launch.String(), "exit": cmd.ProcessState.ExitCode(),
			"error": fmt.Sprint(err), "stdout": out.String(), "stderr": diag.String(),
		})
		if writeErr != nil {
			cancel()
		}
		done <- writeErr
	}()
	err := x.record("launched", fields{"launch_elapsed": launch.String()})
	if err == nil {
		err = x.observe(ctx, old)
	}
	// Give Lima the remaining budget to finish after independent success.
	// An SSH trust failure or evidence error ends the run immediately.
	if err != nil {
		cancel()
	}
	return errors.Join(err, <-done)
}

func (x *experiment) observe(ctx context.Context, old string) error {
	delay := time.Second
	for attempt := 1; ctx.Err() == nil; attempt++ {
		request, cancel := context.WithTimeout(ctx, x.request)
		id, err := x.check(request)
		cancel()
		if e := x.record("observation", fields{"attempt": attempt, "boot_id": id, "error": fmt.Sprint(err)}); e != nil {
			return e
		}
		if ctx.Err() != nil {
			break
		}
		if err == nil && id != old {
			return nil
		}
		if err != nil && !errors.Is(err, limavm.ErrTransient) {
			return err
		}
		pause := min(10*time.Second, delay-delay/10+randv2.N(delay/5))
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
		delay = min(10*time.Second, 2*delay)
	}
	return fmt.Errorf("%w: %v", inconclusive, ctx.Err())
}
