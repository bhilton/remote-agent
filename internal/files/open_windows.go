package files

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// shareEverything lets other programs read, write, rename and remove a file
// while the agent has it open.
const shareEverything = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

// Open opens the file at path for reading, in a way that leaves every other
// program free to write to it, rename it and remove it.
//
// os.Open does not do that on Windows: it shares a file for reading and
// writing only, and while such a handle is open no program can rename or
// remove the file. An agent that follows a log file would stop the program
// that owns the log from rotating it. So the file is opened here with
// FILE_SHARE_DELETE as well.
func Open(path string) (*os.File, error) {
	handle, err := open(path, windows.GENERIC_READ, windows.FILE_ATTRIBUTE_NORMAL)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

func open(path string, access, attributes uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	// Without security attributes the handle is not inherited by the
	// processes the agent starts.
	return windows.CreateFile(name, access, shareEverything, nil, windows.OPEN_EXISTING, attributes, 0)
}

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
	handle, err := open(path, 0, windows.FILE_FLAG_BACKUP_SEMANTICS)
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
