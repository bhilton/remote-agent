package agent

import (
	"fmt"
	"os"
	"testing"
	"testing/fstest"
)

func TestLinuxRelease(t *testing.T) {
	root := fstest.MapFS{}
	check := func(wantID, wantVersion string) {
		t.Helper()
		id, version := linuxRelease(root)
		if id != wantID || version != wantVersion {
			t.Errorf("got %q %q, want %q %q", id, version, wantID, wantVersion)
		}
	}
	check("", "")
	root["usr/lib/os-release"] = &fstest.MapFile{Data: []byte("ID='ubuntu'\nVERSION_ID=\"24.04\"\n")}
	check("ubuntu", "24.04")
	root["etc/os-release"] = &fstest.MapFile{Data: []byte("ID=debian\nVERSION_ID=\"unfinished\n")}
	check("debian", "")
	root["etc/os-release"] = &fstest.MapFile{Data: []byte("VERSION_ID=12\n")}
	check("", "12")
}

func TestLinuxEffectiveUser(t *testing.T) {
	t.Setenv("USER", "misleading")
	uid := os.Geteuid()
	passwd := &fstest.MapFile{Data: []byte(fmt.Sprintf("other:x:%d:0::/:/bin/sh\n", uid+1))}
	root := fstest.MapFS{"etc/passwd": passwd}
	if got := linuxUser(root, uid); got != "" {
		t.Errorf("unlisted effective UID reported as %q", got)
	}
	passwd.Data = fmt.Appendf(passwd.Data, "actual:x:%d:0::/:/bin/sh\n", uid)
	if got := linuxUser(root, uid); got != "actual" {
		t.Errorf("got %q, want actual", got)
	}
}
