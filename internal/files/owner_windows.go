package files

import (
	"io/fs"
	"os"
)

// keepOwner does nothing on Windows. A new file there gets the owner and
// the access control list of a new file in its directory, and ADR 0032
// leaves it at that.
func keepOwner(*os.File, fs.FileInfo) error {
	return nil
}
