package agent

import (
	"bufio"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"github.com/bhilton/remote-agent/internal/server"
)

func platformContext(info *server.AgentInfo) {
	root := os.DirFS("/")
	info.OSDistribution, info.OSVersion = linuxRelease(root)
	uid := os.Geteuid()
	info.Elevated = new(uid == 0)
	info.User = linuxUser(root, uid)
}

// The local release file replaces the vendor file even if it gives only one field.
func linuxRelease(root fs.FS) (id, version string) {
	data, err := fs.ReadFile(root, "etc/os-release")
	if err != nil {
		data, err = fs.ReadFile(root, "usr/lib/os-release")
		if err != nil {
			return "", ""
		}
	}
	for line := range strings.Lines(string(data)) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || value == "" {
			continue
		}
		if quote := value[0]; quote == '"' || quote == '\'' {
			if len(value) < 2 || value[len(value)-1] != quote {
				continue
			}
			value = value[1 : len(value)-1]
		}
		switch key {
		case "ID":
			id = value
		case "VERSION_ID":
			version = value
		}
	}
	return id, version
}

// In a static build os/user can fall back to $USER for an unlisted UID.
// An inherited environment variable cannot identify the effective account.
func linuxUser(root fs.FS, uid int) string {
	file, err := root.Open("etc/passwd")
	if err != nil {
		return ""
	}
	defer file.Close()
	id := strconv.Itoa(uid)
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		line := lines.Text()
		if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.SplitN(line, ":", 4)
		if len(fields) == 4 && fields[2] == id {
			return fields[0]
		}
	}
	return ""
}
