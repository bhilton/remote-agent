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
//
// A program that waits never waits longer than a minute, so that a case that
// fails leaves nothing running.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// maxWait bounds how long an await step waits.
const maxWait = time.Minute

// exitUsage is the exit code for a mistake in the suite itself. Cases use
// small codes of their own, so this one stands out.
const exitUsage = 99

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
