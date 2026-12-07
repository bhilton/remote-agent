// Command testprog is the program that the acceptance suite asks agents to
// run. It behaves the same on every operating system, which the system's own
// tools do not.
//
//	testprog dump ARGUMENT...
//
// prints one JSON object that holds the arguments exactly as the program
// received them, its working directory, the environment variables whose
// names start with TESTPROG_, and whether it inherited a PATH.
//
//	testprog steps STEP...
//
// carries out the steps in order. A step is a name, a colon and a value:
//
//	out:TEXT     write TEXT to stdout
//	err:TEXT     write TEXT to stderr
//	line:TEXT    write TEXT and a line feed to stdout
//	bytes:       write the 256 byte values, in order, to stdout
//	mark:PATH    append one line to the file at PATH
//	await:PATH   wait until the file at PATH exists
//	exit:CODE    exit with CODE
//	handle:PATH  from now on, a request to stop appends one line to the file
//	             at PATH and ends the program with exit code 21
//	ignore:PATH  from now on, a request to stop appends one line to the file
//	             at PATH and is otherwise ignored
//	spawn:STEPS  start another testprog and go on without waiting for it;
//	             its steps are separated by "|"
//	listen:PATH  listen on a port of the loopback address for as long as the
//	             program runs, and write the address to the file at PATH
//	ppid:PATH    write the ID of the process that started this program to
//	             the file at PATH
//
// A request to stop is the termination signal, and on Windows a console
// break event. A case tells whether a program is still running by whether
// its port accepts a connection: the port is gone the moment the program
// is, whatever ended it.
//
// A program that waits never waits longer than a minute, so that a case that
// fails leaves nothing running.
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// maxWait bounds how long an await step waits.
const maxWait = time.Minute

// exitUsage is the exit code for a mistake in the suite itself. Cases use
// small codes of their own, so this one stands out.
const exitUsage = 99

// exitStopped is the exit code of a program that ended because it was asked
// to stop, after a handle step.
const exitStopped = 21

func main() {
	if len(os.Args) < 2 {
		usage("no mode given")
	}
	switch os.Args[1] {
	case "dump":
		dump(os.Args[2:])
	case "steps":
		for _, step := range os.Args[2:] {
			carryOut(step)
		}
	default:
		usage("unknown mode " + os.Args[1])
	}
}

func usage(problem string) {
	fmt.Fprintln(os.Stderr, "testprog:", problem)
	os.Exit(exitUsage)
}

func dump(arguments []string) {
	cwd, err := os.Getwd()
	if err != nil {
		usage(err.Error())
	}
	environment := map[string]string{}
	for _, entry := range os.Environ() {
		if name, value, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "TESTPROG_") {
			environment[name] = value
		}
	}
	report := map[string]any{
		"args":           arguments,
		"cwd":            cwd,
		"env":            environment,
		"inherited_path": os.Getenv("PATH") != "",
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		usage(err.Error())
	}
}

func carryOut(step string) {
	name, value, found := strings.Cut(step, ":")
	if !found {
		usage("step without a colon: " + step)
	}
	switch name {
	case "out":
		fmt.Fprint(os.Stdout, value)
	case "err":
		fmt.Fprint(os.Stderr, value)
	case "line":
		fmt.Fprintln(os.Stdout, value)
	case "bytes":
		all := make([]byte, 256)
		for i := range all {
			all[i] = byte(i)
		}
		_, _ = os.Stdout.Write(all)
	case "mark":
		mark(value)
	case "await":
		await(value)
	case "exit":
		code, err := strconv.Atoi(value)
		if err != nil {
			usage("exit code: " + err.Error())
		}
		os.Exit(code)
	case "handle":
		onStopRequest(func() { mark(value); os.Exit(exitStopped) })
	case "ignore":
		onStopRequest(func() { mark(value) })
	case "spawn":
		spawn(strings.Split(value, "|"))
	case "listen":
		listen(value)
	case "ppid":
		writeWhole(value, strconv.Itoa(os.Getppid()))
	default:
		usage("unknown step " + name)
	}
}

func mark(path string) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		usage(err.Error())
	}
	defer file.Close()
	fmt.Fprintln(file, "run")
}

func await(path string) {
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	usage("waited too long for " + path)
}

// onStopRequest calls react for every request to stop. Go delivers a
// console break event on Windows as an interrupt.
func onStopRequest(react func()) {
	requests := make(chan os.Signal, 4)
	signal.Notify(requests, os.Interrupt, syscall.SIGTERM)
	go func() {
		for range requests {
			react()
		}
	}()
}

// spawn starts another testprog that carries out the steps. It writes where
// this program writes, as a program started by a script would.
func spawn(steps []string) {
	child := exec.Command(os.Args[0], append([]string{"steps"}, steps...)...)
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		usage(err.Error())
	}
}

// listen accepts connections on a port that the operating system chooses,
// and closes each at once.
func listen(path string) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		usage(err.Error())
	}
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			_ = connection.Close()
		}
	}()
	writeWhole(path, listener.Addr().String())
}

// writeWhole writes a file so that a reader never finds part of the
// content: under another name first, then renamed into place.
func writeWhole(path, content string) {
	partial := path + ".partial"
	if err := os.WriteFile(partial, []byte(content), 0o600); err != nil {
		usage(err.Error())
	}
	if err := os.Rename(partial, path); err != nil {
		usage(err.Error())
	}
}
