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
  file on Windows, `bash` with a `.sh` file elsewhere.
- **Argument list.** The runner starts the program directly, with no shell.

Windows scripts require an absolute drive-letter working directory such
as `C:\tests`. The runner checks the supplied directory or, when omitted,
its inherited directory before launching the shell. If the directory
cannot be determined or has another form, the command finishes with
[`start_failed`](0027-start-requests.md). An explicit drive path works
even when the agent starts on a share.

[Hosted observations](../experiments/2026-12-windows-unc-cwd.md) show that
`cmd.exe` can silently change where relative operations take effect, even
for extended local paths. Direct programs can use these directories.
With `argv` the caller chooses the program and is responsible for its
directory handling, including when naming an interpreter.

## Alternatives considered
- **Wrap scripts in drive mapping commands.** This changes the directory
  visible to the script and makes the wrapper responsible for temporary
  drive allocation, cleanup and preserving the shell's exit code.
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
- Direct file capture avoids waiting for a background process to close
  an output pipe (ADR 0005). The runner still waits for default
  [leftover cleanup](0018-leftover-child-processes.md).
- Line endings and character encoding of the script file must suit the
  interpreter ([ADR 0026](0026-script-files.md)).
