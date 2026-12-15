//go:build !acceptance_bundle && !windows

package acceptance

import (
	"errors"

	"golang.org/x/sys/unix"
)

func socketInterrupted(err error) bool {
	return errors.Is(err, unix.ECONNREFUSED) ||
		errors.Is(err, unix.ECONNRESET) ||
		errors.Is(err, unix.ECONNABORTED) ||
		errors.Is(err, unix.EHOSTUNREACH) ||
		errors.Is(err, unix.ENETUNREACH) ||
		errors.Is(err, unix.ETIMEDOUT)
}
