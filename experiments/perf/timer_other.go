//go:build !windows

package main

import "time"

type tlsInstant time.Time

func tlsNow() tlsInstant {
	return tlsInstant(time.Now())
}

func (start tlsInstant) elapsed() time.Duration {
	return time.Since(time.Time(start))
}
