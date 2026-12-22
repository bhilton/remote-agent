//go:build !linux

package process

import "github.com/bhilton/remote-agent/internal/fileio"

func readOutcomeFile(path string) ([]byte, error) {
	return fileio.ReadFile(path)
}
