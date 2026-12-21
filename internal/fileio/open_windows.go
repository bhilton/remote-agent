// Package fileio reads files that other processes can rename during a read.
package fileio

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// Open opens a file for reading while allowing renames.
func Open(path string) (*os.File, error) {
	handle, err := OpenHandle(path, windows.GENERIC_READ, windows.FILE_ATTRIBUTE_NORMAL)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// OpenHandle opens an existing file with the given access and flags.
func OpenHandle(path string, access, attributes uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	// A rename can expose the new name while Windows still holds delete
	// access. Sharing delete also lets log owners rotate files we hold.
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	// Nil security attributes keep the handle out of child processes.
	return windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, attributes, 0)
}

// ReadFile reads a file published by rename at a clean absolute state path.
func ReadFile(path string) ([]byte, error) {
	// CreateFile needs the extended prefix for long local paths on machines
	// with long paths disabled. State paths use backslashes and have no
	// dot components, as required by the extended form.
	if len(path) >= windows.MAX_PATH && path[1:3] == `:\` {
		path = `\\?\` + path
	}
	file, err := Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}
