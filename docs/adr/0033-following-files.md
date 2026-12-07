# 0033. Files are followed by looking at them, and the cursor holds the state

- **Status:** accepted
- **Date:** 2026-12-07

## Context
A client must be able to follow a set of log files that a process writes
(LOG-2): files named by patterns, files that do not exist yet, and files
that are rotated (LOG-4). Access should be event based and must survive a
broken connection (LOG-3). The agent holds no state per client anywhere
else ([ADR 0016](0016-waiting-for-completion.md)), and state that it kept
for a follower would be lost with every restart of the agent.

Earlier records expected operating system file notifications to arrive with
this milestone, and to replace two places that look at intervals: the
agent's look at followed output
([ADR 0028](0028-output-by-offset.md)) and the runner's look for a control
file ([ADR 0029](0029-runner-lock-and-control-files.md)). Whether the
polling is acceptable was Q53.

Notifications do not carry following on their own on any target. They are
not delivered on network and some virtual file systems. On Linux they report
a name and not which file had it, a queue can overflow, and a watch on a
directory that does not exist yet is not possible. On Windows a write is
reported when the directory entry is updated, which for a file that a
program keeps open can be long after the bytes were written; that is the
common case for a log. Every implementation therefore needs the periodic
look as well, and the notifications only shorten the time to the next one.

Rotation on Windows depends on how the agent holds a file. A spike on the
hosted Windows machine showed that a file the agent holds with all three
sharing rights can be renamed and removed by its owner, that the name can be
used again at once, and that the agent's handle keeps showing the bytes
written to the file, and its truncation. A file opened the usual way cannot
be renamed.

## Decision
**Following is polling.** While a client follows, the agent looks at the
patterns and the files at a fixed interval. Nothing is watched when nobody
follows, so an idle agent does nothing (PERF-1). No notification library is
added.

- `GET /v1/follow` looks four times a second.
- A followed read of one file (`follow=true` on file content and on
  captured output) looks ten times a second.
- The runner keeps looking for a control file four times a second.

**One request, many files.** `GET /v1/follow` takes `path` up to 64 times.
Each is an absolute path whose elements may hold the wildcards `*`, `?` and
`[a-z]`; a wildcard never crosses a directory. Only regular files are
followed, at most 256 at a time. A pattern that matches nothing is not an
error: files are picked up when they appear.

**A file is its identity, not its name.** The agent keeps a followed file
open and knows it by the identity the file system gives it: device and inode
on Unix, volume serial number and file index on Windows. At every look it
compares the names with the identities.

- The file has another name that matches a pattern: `renamed`, and it is
  still followed.
- Its name now belongs to another file: the old file is delivered to its
  end and reported `rotated`; the new one is `found` and delivered from its
  start.
- It is shorter than what was delivered: `truncated`, and it is delivered
  again from offset zero.
- It is gone: delivered to its end from the open handle, then `removed`.
- It was renamed to a name that matches no pattern, and nothing took its
  name: it is still followed. A rotation that creates the new file a moment
  after the rename looks like this for an instant.

**The response is frames.** The content type is
`application/vnd.remote-agent.follow`. A frame is one line of JSON. A frame
with the event `data` is followed by exactly `len` raw bytes of the file.
The events are `found`, `data`, `renamed`, `rotated`, `truncated`,
`removed`, `lost`, `error` and `cursor`. A file is named once, in `found`,
and referred to by a number afterwards.

**The cursor holds everything.** Frames come in groups, and each group ends
with a `cursor` frame. The cursor describes every followed file: its path,
its identity, the offset delivered so far, and a checksum of its first
bytes. It is compressed and encoded for a query parameter, and it carries a
version. A client treats it as opaque.

A client acts on a group when its cursor has arrived and keeps that cursor.
After a broken response it asks again with it, and receives every event
after that group exactly once. This also holds across a restart of the
agent, because the agent keeps nothing.

With a cursor, the agent finds each file again by its identity: under its
old name, or under another name in the same directory, which covers a
rotation while the client was away. The checksum of the first bytes guards
against an identity that the file system gave to a new file. A file that
cannot be found is reported `lost` with the offset that was delivered, so
the client knows that bytes may be missing instead of receiving a silent
gap.

**Quiet and ending.** At least every 15 seconds a cursor frame is sent, so a
client can tell quiet files from an agent it no longer reaches. A follow
response never ends normally. With `once=true` it delivers what is there and
ends normally, with a cursor; a client can so collect logs at intervals of
its own choosing with the same exactly-once behavior.

**Fairness and bounds.** One look delivers at most 1 MiB, in chunks of at
most 64 KiB, and takes the files in turn, so that one busy file does not
hold back the others, and the memory per request is bounded.

## Alternatives considered
- **File notifications with polling as the fallback.** This is what the
  earlier records expected. It means a library per operating system or a
  third-party one, two code paths that must agree, and the polling path
  still decides what is correct. What it buys is latency below a quarter of
  a second, which no requirement asks for, and less work while following
  files that do not change. That work is one `stat` call per file four times
  a second, and only while a client follows. Notifications can be added
  behind the same interface if a measurement shows the need.
- **Notifications for the runner's control file.** The runner would need
  the notification code on every system to save four `stat` calls a second
  per running process. The request to stop already arrives within a quarter
  of a second.
- **A cursor after every frame.** The cursor grows with the number of
  files, so a busy stream would be mostly cursors.
- **A cursor that is a number, with the state kept by the agent.** It would
  be short. The agent would have to keep state per client, and lose it in a
  restart, which LOG-3 rules out.
- **Server-sent events or newline-delimited JSON with encoded data.** Logs
  are arbitrary bytes. Encoding them costs a third in size and processor
  time on both ends.
- **Multipart responses.** The boundary handling is harder for a client to
  get right than a line and a length.
- **Following by name only**, as `tail -F` does. The end of a rotated file
  is lost when the rotation happens between two looks, and a restart of the
  stream cannot tell the old file from the new one.
- **Recursive patterns (`**`).** They make the cost of one look depend on
  the size of a tree. A client can name the directories.
- **One request per file.** The client would need a connection per log
  file and would have to do the pattern matching and the discovery itself.

## Consequences
- The same code follows on every operating system, and the acceptance suite
  proves rotation with a real second process on each of them.
- Data reaches a client up to a quarter of a second after it was written,
  and a tenth of a second for a single followed file.
- Q53 is answered: the polling stays, and its cost is a few `stat` calls a
  second per running process and per followed file.
- A file that is truncated and grows past the delivered offset between two
  looks is not noticed as truncated. The client receives the bytes past its
  offset and misses the ones before.
- Rotation by copying and truncating, with a pattern that also matches the
  copy, delivers the content twice: once from the original and once from
  the copy. The copy is a new file to the file system.
- Bytes written to a rotated file after the new file took its name are not
  delivered. A program that rotates by renaming normally stops writing to
  the old file first.
- A file that is removed and whose content was not delivered before the
  agent's next look is still delivered, because the agent holds it open.
  When the agent did not hold it yet, the content is gone and nothing
  reports it; with a cursor that knew the file, it is reported `lost`.
- A file system that gives no stable identities, or that reuses one for a
  new file with the same first bytes, can mislead a resume. The first is
  not known for any supported file system; the second needs two files that
  begin alike, and then delivers the new file from the old offset.
- The cursor grows with the number of files, about 100 bytes per file
  before compression. With 256 files it is still a few kilobytes. It is
  sent as a query parameter, so a client or a proxy with a low limit on the
  length of a request line limits the number of files.
- On Windows 10 builds where a removed file keeps its name until the last
  handle is closed, the agent closes a removed file as soon as it has
  delivered it, and a new file with the same name can be created only then.
  This was not measured on Windows 10 (Q54).
