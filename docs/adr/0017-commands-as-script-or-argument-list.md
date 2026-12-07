# 0017. A command is a script file or an argument list

- **Status:** accepted
- **Date:** 2026-12-06

## Context
Commands sent to the agent are often long shell commands with redirection,
pipes and several steps. Passing such text through a process's argument list
is unreliable, above all on Windows, where the command interpreter and the
operating system quote arguments by different rules.

## Decision
A start request carries the command in one of two forms.

- **Script.** The client sends shell text. The agent does not parse it. It
  writes the text to a script file in the process's state directory and the
  runner starts the platform's shell on that file: `cmd.exe` with a `.bat`
  file on Windows, `bash` with a `.sh` file elsewhere. The client may name a
  different interpreter.
- **Argument list.** The runner starts the program directly, with no shell.

## Alternatives considered
- **Argument list only**, with clients wrapping shell text themselves. Pushes
  the quoting problem onto every client.
- **The agent parses shell text.** It would have to imitate each shell.

## Consequences
- The script file stays in the process's state directory, so the exact command
  that ran is part of the evidence (REL-1).
- The tracked process is the shell. The exit code is the shell's, and what
  that means is decided by the script (for example, a failing step in the
  middle of a script may not change it).
- Stopping must reach the shell's children, which is why the whole process
  tree is tracked (ADR 0014).
- Output that the script redirects itself goes where the script says. It is
  followed like any other log file (LOG-2). Only what remains on stdout and
  stderr is captured by the agent.
- Because output goes straight to files (ADR 0005), a background process left
  behind by the script cannot delay the report that the script finished.
- Line endings and character encoding of the script file must suit the
  interpreter. To be settled with the first Windows implementation.
