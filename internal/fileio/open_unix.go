//go:build unix

// Package fileio reads files that other processes can rename during a read.
package fileio

import "os"

// Open opens a file for reading while allowing renames.
func Open(path string) (*os.File, error) {
	return os.Open(path)
}

// ReadFile reads a file published by rename.
func ReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}
