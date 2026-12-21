package files

import (
	"os"
	"unsafe"

	"github.com/bhilton/remote-agent/internal/fileio"
	"golang.org/x/sys/windows"
)

// standardInfo is FILE_STANDARD_INFO of the Windows API.
type standardInfo struct {
	AllocationSize int64
	EndOfFile      int64
	NumberOfLinks  uint32
	DeletePending  byte
	Directory      byte
}

// Inspect describes an open file. It asks the operating system about the
// file itself and not about a name, so the answer is about this file even
// after it was renamed or removed.
func Inspect(file *os.File) (Held, error) {
	handle := windows.Handle(file.Fd())
	id, err := identityOf(handle)
	if err != nil {
		return Held{}, &os.PathError{Op: "GetFileInformationByHandle", Path: file.Name(), Err: err}
	}
	var standard standardInfo
	err = windows.GetFileInformationByHandleEx(handle, windows.FileStandardInfo,
		(*byte)(unsafe.Pointer(&standard)), uint32(unsafe.Sizeof(standard)))
	if err != nil {
		return Held{}, &os.PathError{Op: "GetFileInformationByHandleEx", Path: file.Name(), Err: err}
	}
	return Held{
		Identity: id,
		Size:     standard.EndOfFile,
		// A removed file that is still open is either marked to be deleted
		// when the last handle closes, or already has no name, depending on
		// the version of Windows and the file system.
		Linked: standard.DeletePending == 0 && standard.NumberOfLinks > 0,
	}, nil
}

// IdentityAt returns the identity of the file that path names now. A
// symbolic link is followed.
func IdentityAt(path string) (Identity, error) {
	// No access right is asked for, so this works for a file the agent may
	// not read. FILE_FLAG_BACKUP_SEMANTICS is what lets CreateFile open a
	// directory.
	handle, err := fileio.OpenHandle(path, 0, windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return Identity{}, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer windows.CloseHandle(handle)
	id, err := identityOf(handle)
	if err != nil {
		return Identity{}, &os.PathError{Op: "GetFileInformationByHandle", Path: path, Err: err}
	}
	return id, nil
}

func identityOf(handle windows.Handle) (Identity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return Identity{}, err
	}
	return Identity{
		Volume: uint64(info.VolumeSerialNumber),
		Index:  uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
	}, nil
}
