package files

import (
	"fmt"
	"strconv"
	"strings"
)

// Identity tells one file on this machine from every other, whatever names
// it has. A file keeps its identity when it is renamed, and a new file that
// takes over the name of another has a different one.
//
// On Linux and macOS it is the device and the inode number, on Windows the
// serial number of the volume and the file index. An inode number can be
// given to a new file once the old one is gone, so an identity proves that
// two files are the same only while one of them is held open.
type Identity struct {
	// Volume identifies the file system the file is on.
	Volume uint64
	// Index identifies the file within that file system.
	Index uint64
}

// String returns the identity as text, for ParseIdentity.
func (id Identity) String() string {
	return strconv.FormatUint(id.Volume, 16) + "-" + strconv.FormatUint(id.Index, 16)
}

// ParseIdentity reads what String returned.
func ParseIdentity(text string) (Identity, error) {
	volume, index, found := strings.Cut(text, "-")
	if !found {
		return Identity{}, fmt.Errorf("file identity %q has no separator", text)
	}
	var id Identity
	var err error
	if id.Volume, err = strconv.ParseUint(volume, 16, 64); err != nil {
		return Identity{}, fmt.Errorf("file identity %q: %w", text, err)
	}
	if id.Index, err = strconv.ParseUint(index, 16, 64); err != nil {
		return Identity{}, fmt.Errorf("file identity %q: %w", text, err)
	}
	return id, nil
}

// Held describes a file that is held open.
type Held struct {
	// Identity is the identity of the file.
	Identity Identity
	// Size is the number of bytes in the file now.
	Size int64
	// Linked is false once the file has no name left: it was removed, and
	// exists only for as long as it is held open.
	Linked bool
}
