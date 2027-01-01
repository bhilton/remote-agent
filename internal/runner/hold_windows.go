package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func holdProbe(dir string, pid uint32) {
	if _, err := os.Stat(filepath.Join(dir, "atomic-hold-235")); err != nil {
		return
	}
	path := filepath.Join(dir, "suspended")
	if err := os.WriteFile(path+".tmp", fmt.Appendf(nil, "%d %d", os.Getpid(), pid), 0600); err != nil {
		panic(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		panic(err)
	}
	time.Sleep(30 * time.Second)
	panic("observer missed gate")
}
