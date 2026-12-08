//go:build unix

package files

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// keepOwner gives the new file the owner and group of the file it is to
// replace, as far as the agent's account may set them: both when it is the
// administrator, otherwise the group when the account is a member of it.
// What it may not set stays that of the agent's account, and that is not an
// error (ADR 0032): refusing would keep an ordinary account from replacing
// a file of a group it shares, which it can otherwise write.
//
// It makes no call when the file has the owner and group already, so a file
// system without owners never sees one.
func keepOwner(file *os.File, replaced fs.FileInfo) error {
	want, ok := replaced.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: the operating system gave no owner", replaced.Name())
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	have, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: the operating system gave no owner", file.Name())
	}
	if have.Uid == want.Uid && have.Gid == want.Gid {
		return nil
	}
	err = file.Chown(int(want.Uid), int(want.Gid))
	if errors.Is(err, fs.ErrPermission) && have.Gid != want.Gid {
		err = file.Chown(-1, int(want.Gid))
	}
	if errors.Is(err, fs.ErrPermission) {
		return nil
	}
	return err
}
