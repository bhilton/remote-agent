# 0026. Script files are UTF-8, and on Windows the runner's console is too

- **Status:** proposed
- **Date:** 2026-12-07

## Context
A command given as shell text is written to a script file and run by the
platform's shell ([ADR 0017](0017-commands-as-script-or-argument-list.md)).
That record left the line endings and the character encoding of the file to
the first Windows implementation. The text arrives as JSON, which is Unicode.
A client typically runs on another operating system than the SUT and writes
line ends as a bare line feed.

The Windows command interpreter reads a batch file as bytes in the code page
of its console, which by default is a legacy code page that depends on the
system's language. It does not read UTF-16, and it takes a byte order mark for
part of the first command.

## Decision
- **Encoding.** The script file holds the text in UTF-8 without a byte order
  mark, on every operating system.
- **Windows console.** The runner switches its console, input and output, to
  the UTF-8 code page (65001) before it starts the command. The command
  inherits the console ([ADR 0025](0025-detaching-the-runner.md)), so the
  command interpreter reads the script file as UTF-8. The same applies to a
  command given as an argument list.
- **Line ends.** On Windows the agent writes every line end of the script as a
  carriage return and a line feed. Elsewhere the text is written as it was
  sent.
- **File name.** `script.bat` on Windows and `script.sh` elsewhere, in the
  process directory.
- **Shell.** On Windows the runner starts `cmd.exe` from the system directory
  with the command line `cmd.exe /d /s /c ""<script file>""`. Elsewhere it
  starts `bash <script file>`, found through PATH.

## What was measured
On the hosted Windows machine, 2026-12-07, a batch file in UTF-8 that creates a
file named `wörk-日本.txt`:

| Console code page | File the batch file created |
|---|---|
| 437, the machine's default | `w├╢rk-µùÑµ£¼.txt` |
| 65001, set by the runner | `wörk-日本.txt`, with the text it was given |

The acceptance suite repeats this through the API on every run.

## Alternatives considered
- **Put `chcp 65001` at the top of the script.** It changes the text the
  client sent, which the agent promises not to do, and it prints a line into
  the captured output unless that is redirected too.
- **Write the file in the system's legacy code page.** Characters outside that
  code page would be lost, and the result would depend on the language of the
  machine.
- **Leave line ends as sent.** The command interpreter accepts a bare line
  feed in most scripts but misreads some, labels in particular. The failures
  depend on where a line falls in the file, so they look random.
- **Rewrite line ends on Unix too**, removing carriage returns. A shell there
  treats a carriage return as part of the command, so a script with them fails
  visibly. Clients that send them are rare, and removing bytes from a script
  that may contain data is the greater risk.
- **`cmd.exe` found through `ComSpec` or PATH.** The environment could then put
  another program in its place.
- **Passing the script path as an ordinary argument.** The command
  interpreter does not read its command line by the rules that arguments are
  normally quoted for. With `/s` and one extra pair of quotes it takes the
  path as it is.

## Consequences
- Non-ASCII text in a script works on Windows whatever the system's language.
- Programs that write text in the console's code page write UTF-8, so captured
  output has one known encoding. A program that expects the legacy code page
  on its console sees UTF-8 instead; a script can switch back with `chcp`.
- `/d` stops the command interpreter from running the commands that the
  registry names for every interpreter start.
- A script file on Windows differs from the text that was sent in its line
  ends only.
- A `%` in the path of the state location would be read as the start of a
  variable by the command interpreter. Such a path is not supported for
  scripts.
- The `interpreter` field of ADR 0017 is not built. PowerShell needs the
  script file to end in `.ps1`, so the field has to say more than which
  program to start (Q49).
- The default shell where `bash` is not installed stays open (Q44).
