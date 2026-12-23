//go:build linux

package acceptance

import (
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type serviceAccount struct{ uid, gid int }

func serviceID(raw string) (int, error) {
	n, err := strconv.ParseUint(raw, 10, 32)
	// chown treats all bits set as "leave unchanged".
	if err != nil || n == 0 || n == 1<<32-1 || strconv.FormatUint(n, 10) != raw {
		return 0, fmt.Errorf("expected positive decimal service ID, got %q", raw)
	}
	return int(n), nil
}

func ordinaryAccount(t *testing.T) serviceAccount {
	uid, gid := os.Getenv("REMOTE_AGENT_SYSTEMD_UID"), os.Getenv("REMOTE_AGENT_SYSTEMD_GID")
	u, err := serviceID(uid)
	if err != nil {
		t.Fatalf("REMOTE_AGENT_SYSTEMD_UID: %v", err)
	}
	g, err := serviceID(gid)
	if err != nil {
		t.Fatalf("REMOTE_AGENT_SYSTEMD_GID: %v", err)
	}
	account, err := user.LookupId(uid)
	if err != nil || account.Uid != uid || account.Gid != gid {
		t.Fatalf("expected existing UID %s with primary GID %s: %v", uid, gid, err)
	}
	if _, err := user.LookupGroupId(gid); err != nil {
		t.Fatal(err)
	}
	return serviceAccount{u, g}
}

func (a serviceAccount) matches(status string) bool {
	for field, id := range map[string]int{"Uid": a.uid, "Gid": a.gid} {
		// Linux reports real, effective, saved and filesystem IDs in that order.
		if !strings.Contains("\n"+status, "\n"+field+":"+strings.Repeat("\t"+strconv.Itoa(id), 4)+"\n") {
			return false
		}
	}
	return true
}

// Keep the controller's private key in its original private directory.
// Only state and work are writable by the service. Their parent stays
// under root control, so neither directory can be replaced by a link.
func (s *testService) stage(t *testing.T, creds *tlsSetup) {
	dir, err := os.MkdirTemp("/var/tmp", "remote-agent-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	share := func(path string, mode os.FileMode) {
		if err := os.Chown(path, 0, s.account.gid); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	copyFile := func(src, name string, mode os.FileMode) string {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, name)
		if err := os.WriteFile(dst, data, 0600); err != nil {
			t.Fatal(err)
		}
		share(dst, mode)
		return dst
	}
	s.binary = copyFile(agentBinary, "remote-agent", 0550)
	s.helper = copyFile(helperBinary, "testprog", 0550)
	for _, name := range []string{"agent.crt", "agent.key", "client-ca.crt"} {
		copyFile(filepath.Join(creds.dir, name), name, 0440)
	}
	s.config, s.state = writeConfig(t, inConfigDir(dir), tlsPaths(""))
	share(s.config, 0440)
	s.work = filepath.Join(dir, "work")
	for _, path := range []string{s.state, s.work} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(path, s.account.uid, s.account.gid); err != nil {
			t.Fatal(err)
		}
	}
	share(dir, 0710)
}

// The ordinary service can plant entries inside work. Never truncate
// an existing file or follow a symlink when opening its gate as root.
func releaseServiceGate(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return f.Close()
}

func serviceMarker(work, name string) (string, error) {
	root, err := os.OpenRoot(work)
	if err != nil {
		return "", err
	}
	defer root.Close()
	// A FIFO or oversized file must not stall privileged cleanup.
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("expected a regular marker %s, got %s", name, info.Mode())
	}
	const limit = 4096
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return "", fmt.Errorf("marker %s exceeds %d bytes", name, limit)
	}
	return string(data), err
}

func serviceGateTimeout(work, gate string) error {
	data, err := serviceMarker(work, gate+".timeout")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("helper expired: %s", data)
}

func TestServiceAccount(t *testing.T) {
	covers(t, "PRIV-1", "ADR 0048")
	for _, bad := range []string{"", "0", "-1", "+1", "01", " 1", "1\nRestart=no", "4294967295", "4294967296", "root"} {
		if _, err := serviceID(bad); err == nil {
			t.Errorf("accepted service ID %q", bad)
		}
	}
	if uid, err := serviceID("1000"); err != nil || uid != 1000 {
		t.Fatalf("ordinary UID %d: %v", uid, err)
	}
	account := serviceAccount{1000, 1001}
	got, err := account.override("/binary", "/config")
	if err != nil || got != "[Service]\nExecStart=\nExecStart=\"/binary\" serve --config \"/config\"\nUser=1000\nGroup=1001\n" {
		t.Fatalf("ordinary override %q: %v", got, err)
	}
	const uid = "Uid:\t1000\t1000\t1000\t1000\n"
	const gid = "Gid:\t1001\t1001\t1001\t1001\n"
	if !account.matches(uid + gid) {
		t.Fatal("rejected ordinary credentials")
	}
	for _, status := range []string{uid, gid, uid + "Gid:\t1001\t0\t1001\t1001\n", gid + "Uid:\t0\t1000\t1000\t1000\n"} {
		if account.matches(status) {
			t.Errorf("accepted status %q", status)
		}
	}
}

func TestServiceDrain(t *testing.T) {
	covers(t, "REL-4", "ADR 0048")
	group := t.TempDir()
	for _, procs := range []string{"", "1234\n", "123\n456\n", "123\n"} {
		if err := os.WriteFile(filepath.Join(group, "cgroup.procs"), []byte(procs), 0600); err != nil {
			t.Fatal(err)
		}
		if err := agentAlone(group, 123); (err == nil) != (procs == "123\n") {
			t.Fatalf("pids %q: %v", procs, err)
		}
	}
	if err := os.Mkdir(filepath.Join(group, "command"), 0700); err != nil {
		t.Fatal(err)
	}
	if agentAlone(group, 123) == nil {
		t.Fatal("ignored empty subgroup")
	}
}

func TestServiceGate(t *testing.T) {
	covers(t, "ADR 0022", "ADR 0048")
	work := t.TempDir()
	marker := filepath.Join(work, "release")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.Symlink(outside, marker); err != nil {
		t.Fatal(err)
	}
	if err := releaseServiceGate(marker); !os.IsExist(err) {
		t.Fatalf("expected exclusive creation to reject symlink, got %v", err)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("unexpected release target: %v", err)
	}
	if err := serviceGateTimeout(work, "release"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker+".timeout", []byte("test expiry"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := serviceGateTimeout(work, "release"); err == nil || !strings.Contains(err.Error(), "test expiry") {
		t.Fatalf("missing expiry evidence: %v", err)
	}
}

func TestServiceMarker(t *testing.T) {
	covers(t, "ADR 0048")
	work := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("123"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(work, "link")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(work, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "large"), make([]byte, 4097), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link", "fifo", "large"} {
		if _, err := serviceMarker(work, name); err == nil {
			t.Errorf("accepted %s marker", name)
		}
	}
}
