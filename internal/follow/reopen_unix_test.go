//go:build unix

package follow

import "os"

func (d *logDir) blockResume(name string) func() {
	d.t.Helper()
	if os.Geteuid() == 0 {
		d.t.Skip("needs permission bits that apply to this account")
	}
	if err := os.Chmod(d.path(name), 0); err != nil {
		d.t.Fatal(err)
	}
	return func() {
		if err := os.Chmod(d.path(name), 0o600); err != nil {
			d.t.Fatal(err)
		}
	}
}
