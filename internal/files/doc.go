// Package files is what the agent does with files that are not its own:
// the files and directories that a client names by path (FILE-1 to FILE-4),
// and the log files that it follows (LOG-2).
//
// Those files belong to other programs, which write, rename and remove them
// while the agent reads. The agent must not get in their way, so every file
// is opened with Open, and a file is recognized by its Identity and not by
// its name (ADR 0032).
//
// The agent runs with the rights of its account, and every authenticated
// client may use all of them (ADR 0007). No path is refused because of
// where it points.
package files
