package boot

import "golang.org/x/sys/unix"

// kernelSession returns the UUID that the kernel makes for each boot
// session. It does not depend on the clock and is readable by every user.
func kernelSession() (string, error) {
	return unix.Sysctl("kern.bootsessionuuid")
}

// safeMode is always false: a macOS safe boot is not reported as a boot
// mode.
func safeMode() bool {
	return false
}
