// Command phase supplies the matched script and executor experiment's process tree.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) != 2 {
		os.Exit(2)
	}
	// Bound the entire role, including file I/O and subprocess waits. An
	// expired fixture must never be mistaken for successful phase cleanup.
	time.AfterFunc(time.Minute, func() { os.Exit(70) })
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(role string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	switch role {
	case "identify":
		return os.WriteFile("identity", []byte(self+"\n"+os.Args[0]), 0600)
	case "probe":
		return os.WriteFile("ran", []byte("yes"), 0600)
	case "executor":
		for _, child := range []string{"tool", "hold"} {
			cmd := exec.Command(self, child)
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("%s: %w", child, err)
			}
		}
		return os.WriteFile("final", []byte("ok"), 0600)
	case "tool", "hold", "helper", "sibling":
		// Only the separate admission control holds grace open during recovery.
		if _, err := os.Stat("delay"); role == "helper" && err == nil {
			signal.Ignore(syscall.SIGTERM)
		}
		if err := os.WriteFile(role+".pid", []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown role %q", role)
	}
	switch role {
	case "tool":
		if err := spawnHelper(exec.Command(self, "helper")); err != nil {
			return err
		}
		return waitFor("tool.exit")
	case "hold":
		return waitFor("finish")
	default:
		answer(role)
		return nil
	}
}

func waitFor(path string) error {
	for {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func answer(role string) {
	var last string
	for {
		// The observer may be replacing the challenge or reading our reply.
		// Advance only after a successful write and retry transient conflicts.
		data, err := os.ReadFile(role + ".ask")
		if err == nil && len(data) != 0 && string(data) != last {
			if os.WriteFile(role+".reply", data, 0600) == nil {
				last = string(data)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}
