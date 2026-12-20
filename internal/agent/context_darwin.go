package agent

import (
	"os"
	"os/user"
	"strconv"

	"golang.org/x/sys/unix"

	"github.com/bhilton/remote-agent/internal/server"
)

func platformContext(info *server.AgentInfo) {
	info.OSVersion, _ = unix.Sysctl("kern.osproductversion")
	uid := os.Geteuid()
	info.Elevated = new(uid == 0)
	if account, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		info.User = account.Username
	}
}
