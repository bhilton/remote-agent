// Command testprog is the program that the acceptance suite asks agents to
// run. It behaves the same on every operating system, which the system's own
// tools do not.
//
//	testprog dump ARGUMENT...
//
// prints one JSON object that holds the arguments exactly as the program
// received them, argv[0], the executable path, the working directory, PWD,
// environment variables starting with TESTPROG_, and whether it inherited
// a PATH.
//
//	testprog context
//
// prints its account, elevation, working directory and temporary directory as JSON.
//
//	testprog steps [-await-timeout=DURATION] STEP...
//
// carries out the steps in order. A step is a name, a colon and a value:
//
//	out:TEXT     write TEXT to stdout
//	err:TEXT     write TEXT to stderr
//	line:TEXT    write TEXT and a line feed to stdout
//	bytes:       write the 256 byte values, in order, to stdout
//	mark:PATH    append one line to the file at PATH
//	await:PATH   wait until the file at PATH exists
//	crash:       terminate abnormally without handling a stop request
//	exit:CODE    exit with CODE
//	handle:PATH  from now on, a request to stop appends one line to the file
//	             at PATH and ends the program with exit code 21
//	ignore:PATH  from now on, a request to stop appends one line to the file
//	             at PATH and is otherwise ignored
//	spawn:STEPS  start another testprog and go on without waiting for it;
//	             its steps are separated by "|"
//	spawn-group:STEPS    spawn in a new process group (Linux)
//	spawn-session:STEPS  spawn in a new session (Linux)
//	pid:PATH     write this program's process ID to PATH
//	listen:PATH  listen on a port of the loopback address for as long as the
//	             program runs, write the address to the file at PATH, and
//	             answer every connection with PATH
//	ppid:PATH    write the ID of the process that started this program to
//	             the file at PATH
//	hold:PATH    open the file at PATH for appending, creating it when it is
//	             missing, and keep it open the way a program keeps its log
//	put:TEXT     write TEXT to the file that is held; "\n" in TEXT is a
//	             line feed
//	repeat:COUNT:PATH  append the bytes at PATH to the held file COUNT times
//	release:     close the file that is held
//	move:A>B     rename the file at A to B
//	remove:PATH  remove the file at PATH
//
// A program that rotates its log closes it, renames it and opens a new one
// under the old name: hold, put, release, move, hold. On Windows a program
// cannot rename a file that it holds open itself.
//
// A request to stop is the termination signal, and on Windows a console
// break event. A case tells whether a program is still running by whether
// its port accepts a connection: the port is gone the moment the program
// is, whatever ended it.
//
// A gate waits at most a minute by default and ends when cleanup removes
// its directory, even if the helper missed the release marker.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// defaultWait is the gate allowance before extended polling starts.
const defaultWait = time.Minute

var awaitTimeout time.Duration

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
	case "context":
		dumpContext()
	case "steps":
		flags := flag.NewFlagSet("steps", flag.ExitOnError)
		flags.DurationVar(&awaitTimeout, "await-timeout", defaultWait, "maximum wait per gate")
		flags.Parse(os.Args[2:])
		if awaitTimeout <= 0 || awaitTimeout > 24*time.Hour {
			usage("invalid await timeout")
		}
		for _, step := range flags.Args() {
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
	executable, err := os.Executable()
	if err != nil {
		usage(err.Error())
	}
	environment := map[string]string{}
	for _, entry := range os.Environ() {
		if name, value, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "TESTPROG_") {
			environment[name] = value
		}
	}
	printReport(map[string]any{
		"args":           arguments,
		"argv0":          os.Args[0],
		"executable":     executable,
		"pwd":            os.Getenv("PWD"),
		"env":            environment,
		"inherited_path": os.Getenv("PATH") != "",
	})
}

func dumpContext() {
	account, err := user.Current()
	if err != nil {
		usage(err.Error())
	}
	printReport(map[string]any{
		"user":     account.Username,
		"elevated": elevated(),
		"temp_dir": os.TempDir(),
	})
}

func printReport(report map[string]any) {
	cwd, err := os.Getwd()
	if err != nil {
		usage(err.Error())
	}
	report["cwd"] = cwd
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
	case "crash":
		must(crash())
		select {}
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
	case "spawn", "spawn-group", "spawn-session":
		spawn(name, strings.Split(value, "|"))
	case "pid":
		writeWhole(value, strconv.Itoa(os.Getpid()))
	case "listen":
		listen(value)
	case "ppid":
		writeWhole(value, strconv.Itoa(os.Getppid()))
	case "hold":
		hold(value)
	case "put":
		put(strings.ReplaceAll(value, `\n`, "\n"))
	case "repeat":
		repeat(value)
	case "release":
		release()
	case "move":
		from, to, found := strings.Cut(value, ">")
		if !found {
			usage("move without a target: " + value)
		}
		must(os.Rename(from, to))
	case "remove":
		must(os.Remove(value))
	default:
		usage("unknown step " + name)
	}
}

// held is the file that the hold step opened.
var held *os.File

func hold(path string) {
	release()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	must(err)
	held = file
}

func put(text string) {
	if held == nil {
		usage("put without a file that is held")
	}
	_, err := held.WriteString(text)
	must(err)
}

func repeat(value string) {
	// The path can contain a drive letter followed by a colon on Windows.
	count, path, _ := strings.Cut(value, ":")
	n, err := strconv.Atoi(count)
	if err != nil || n <= 0 || path == "" {
		usage("expected repeat:COUNT:PATH with a positive count")
	}
	if held == nil {
		usage("repeat without a file that is held")
	}
	data, err := os.ReadFile(path)
	must(err)
	for range n {
		_, err := held.Write(data)
		must(err)
	}
}

func release() {
	if held == nil {
		return
	}
	must(held.Close())
	held = nil
}

// must ends the program when a step failed, so that the case sees a wrong
// exit code instead of waiting for something that never comes.
func must(err error) {
	if err != nil {
		usage(err.Error())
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
	start := time.Now()
	pause := 10 * time.Millisecond
	var checkDir time.Time
	var err error
	attempts := 0
	for time.Since(start) < awaitTimeout {
		attempts++
		_, err = os.Stat(path)
		if err == nil && time.Since(start) < awaitTimeout {
			return
		}
		// Cleanup may remove the release marker before a delayed helper
		// notices it. Check the directory only occasionally to limit I/O.
		if time.Now().After(checkDir) {
			if _, dirErr := os.Stat(filepath.Dir(path)); os.IsNotExist(dirErr) {
				usage("gate directory removed: " + path)
			}
			checkDir = time.Now().Add(time.Second)
		}
		if time.Since(start) >= defaultWait {
			pause = min(time.Second, pause*2)
		}
		time.Sleep(min(pause, awaitTimeout-time.Since(start)))
	}
	message := fmt.Sprintf("gate %s allowance %s, elapsed %s, attempts %d, last stat: %v", path, awaitTimeout, time.Since(start), attempts, err)
	// A child can exit unnoticed while the runner waits out a grace
	// period. Leave evidence even when the parent owns the exit status.
	writeWhole(path+".timeout", message)
	usage(message)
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
func spawn(name string, steps []string) {
	child := exec.Command(os.Args[0], append([]string{"steps", "-await-timeout=" + awaitTimeout.String()}, steps...)...)
	if name != "spawn" {
		child.SysProcAttr = spawnAttrs(name)
	}
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		usage(err.Error())
	}
}

// listen accepts connections on a port that the operating system chooses,
// answers each with the path it was given, and closes it.
//
// The answer is how a case tells this program from another one. The port
// alone cannot: once this program has ended, the operating system gives
// its port to the next program that asks for any port.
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
			_, _ = io.WriteString(connection, path)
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
