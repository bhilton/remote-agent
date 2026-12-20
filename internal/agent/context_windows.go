package agent

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/bhilton/remote-agent/internal/server"
)

func platformContext(info *server.AgentInfo) {
	version := windows.RtlGetVersion()
	info.OSVersion = fmt.Sprintf("%d.%d.%d", version.MajorVersion, version.MinorVersion, version.BuildNumber)
	token := windows.GetCurrentProcessToken()
	info.Elevated = tokenElevation(token)
	user, err := token.GetTokenUser()
	if err != nil {
		return
	}
	name, domain, _, err := user.User.Sid.LookupAccount("")
	if err != nil || name == "" {
		return
	}
	if domain != "" {
		name = domain + `\` + name
	}
	info.User = name
}

// Token.IsElevated reports false on error, but a failed query means unknown.
func tokenElevation(token windows.Token) *bool {
	var value, size uint32
	const length = uint32(unsafe.Sizeof(value))
	err := windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&value)), length, &size)
	if err != nil || size != length {
		return nil
	}
	return new(value != 0)
}
