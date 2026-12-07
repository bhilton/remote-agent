// Package follow delivers what is appended to files, for as long as a
// client listens (LOG-2, LOG-3, LOG-4, ADR 0033).
//
// A Follower follows every file that matches one of its patterns. It finds
// files that appear later, keeps to a file when the file is renamed, reads
// a file that was rotated away or removed to its end, and says when a file
// was truncated. What it delivers is a sequence of events.
//
// The agent keeps nothing about a client. Everything a Follower knows is in
// its cursor, a piece of text that the client hands back to go on where a
// connection broke off, also after the agent was restarted.
//
// A Follower looks at its files at intervals; it is not told about changes
// by the operating system. It holds every file it follows open, opened so
// that the program that owns the file can still rename and remove it
// (package files).
package follow
