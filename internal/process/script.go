package process

import (
	"runtime"
	"strings"
)

// scriptFile returns the name and the content of the file that holds a
// script on the operating system goos (ADR 0017, ADR 0026).
//
// The content is the text in UTF-8 without a byte order mark; the command
// interpreter of Windows would take a mark for the start of the first
// command. The name ends the way the platform's shell expects.
//
// On Windows every line ends with a carriage return and a line feed. The
// command interpreter mostly accepts a bare line feed, but it then misreads
// some scripts, labels in particular, and a client on another system
// naturally sends bare line feeds. Elsewhere the text is left alone: what a
// shell there makes of a carriage return is the client's business.
func scriptFile(goos, text string) (name string, content []byte) {
	if goos != "windows" {
		return "script.sh", []byte(text)
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return "script.bat", []byte(strings.ReplaceAll(text, "\n", "\r\n"))
}

// ScriptFileFor returns the name and content of the script file on the
// operating system this program runs on.
func ScriptFileFor(text string) (name string, content []byte) {
	return scriptFile(runtime.GOOS, text)
}
