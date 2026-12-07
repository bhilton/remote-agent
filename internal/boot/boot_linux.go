package boot

import (
	"os"
	"strings"
)

// bootIDFile holds a random UUID that the kernel makes once, when it starts.
// It does not depend on the clock and is readable by every user.
const bootIDFile = "/proc/sys/kernel/random/boot_id"

func kernelSession() (string, error) {
	data, err := os.ReadFile(bootIDFile)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// safeMode is always false: Linux has no safe mode that the kernel reports.
func safeMode() bool {
	return false
}
