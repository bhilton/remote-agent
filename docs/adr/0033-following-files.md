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
- It no longer holds what was delivered: `truncated`, and it is delivered
  again from offset zero. That is a file that has become shorter, and also
  one that was emptied and written again to its old length or past it,
  which its size does not show.
- It is gone: delivered to its end from the open handle, then `removed`.
- It was renamed to a name that matches no pattern, and nothing took its
  name: it is still followed. A rotation that creates the new file a moment
  after the rename looks like this for an instant. This rule also applies
  when resuming from a cursor during that interval.

A pending rotation ends when the agent reports `rotated`. If a pass
observes the same file under a matching name before then, the agent keeps
its file number and offset and reports `renamed` only if the name changed.
Within a request, the disappearance of the replacement alone does not
cancel a pending rotation. A cursor records positions without a pending
rotation flag. On reconnect the agent uses the names it can observe,
so it keeps following a recovered file if the original name is vacant.

**A read checks that the file continues what was delivered.** The agent
keeps the last 256 bytes it delivered of each file. Every read of a file
starts at those bytes and compares them, in the same read that asks for the
new ones, so that nothing can change the file between the comparison and
the read. A file that differs there was written anew. The bytes are kept
from what was delivered and never read back from the file later, because a
later read would take rewritten content for delivered content. A followed
read of one file (`follow=true`) checks in the same way and ends when the
file no longer continues what it sent.

**Read errors.** The agent reports a read failure once and retries on the
next pass from the last delivered offset. Keeping the handle and position
lets a request recover without delivering bytes twice. If a file being
drained after rotation or removal cannot be read, the agent gives it up
and drops it from the cursor. Otherwise an unreadable file could occupy
a slot indefinitely after its name has passed to another file.

**Temporary failures on resume.** If a saved identity is still visible
but the agent cannot open or inspect it or read its trailing bytes, keep
the position pending. Report an `error` with the logical path and no
file number once per ongoing problem in this response. Issue `found` only
after recovery, with the usual checks for truncation and changed content.
A failure to read the saved bytes does not establish that they changed.

Include pending positions in each version 1 cursor alongside progress on
other files. Each reserves its identity and one of the 256 slots without
holding a handle. An alias cannot restart that file at zero. Track the
latest matching name even between retries. If only that name changes,
send a cursor without repeating the error. During a rename gap keep
that name in the cursor so a reconnect searches the right directory
and checks the right name for a replacement. A remembered location
outside the pattern only helps the current request avoid repeated
directory searches.

Continuous follow retries at the polling interval, even when other logs
are busy. A one-shot request need not wait for access to return. Commit
its cursor with the batch because retrying an older cursor can duplicate
[progress on other logs](../experiments/2026-12-follow-reopen.md).
When a replacement takes the name and the old identity has no matching
name, attempt to drain it immediately. The replacement could disappear
before the next retry. If the old file still cannot be read, report the
abandonment as a distinct path error and release the position. A vacant
name alone does not justify abandoning an unreadable file.

**The response is frames.** The content type is
`application/vnd.remote-agent.follow`. A frame is one line of JSON. A frame
with the event `data` is followed by exactly `len` raw bytes of the file.
The events are `found`, `data`, `renamed`, `rotated`, `truncated`,
`removed`, `lost`, `error` and `cursor`. A file is named once, in `found`,
and referred to by a number afterwards.

**The cursor holds everything.** Frames come in groups, and each group ends
with a `cursor` frame. The cursor describes every followed file: its path,
its identity, the next byte offset and a checksum of up to 256 bytes
immediately before that offset. It is compressed and encoded for a query
parameter, and it carries a version. A client treats it as opaque. The
agent refuses a cursor with more than 256 positions before matching paths,
or a position with a positive offset and no checksum (`400 invalid_cursor`).
At offset zero there is nothing to check.

**Compatibility across releases (Q67.5b).** A controller may hold a cursor
between jobs even when the agent is idle. Upgrades and rollbacks must
resume from that cursor on the same machine (ADR 0013). In version 1
an older reader ignores unknown fields and drops them when issuing the
next cursor. Add only fields that are safe both to ignore and to lose.
Resume must still work after a round trip through the older agent.
An unsupported version returns 400 `invalid_cursor`. The controller decides
how to recover. Starting over can repeat bytes and a new end checkpoint
can skip unread bytes.

Version 1 uses unpadded URL-safe base64 over raw DEFLATE of JSON. Preserve
`v` (version), `f` (positions), and each position's `p` (path), `i`
(hexadecimal volume and file index separated by a hyphen), `o` (byte
offset) and `t` (first eight bytes of SHA-256 in lowercase hex over the
last up to 256 bytes). At offset zero, include `o` and omit `t`. Use an
empty array for `f` when there are no files. Compression output and JSON
field order may vary. Keep [historical cursors](../../internal/follow/testdata/compatibility/README.md)
to check the reader and check new output independently against these fields.
The development baseline may change with review until the first deployment
(ADR 0021). Keep deployed fixtures immutable.

A client acts on a group when its cursor has arrived and keeps that cursor.
After a broken response it asks again with it, and the agent goes on after
that group. This also holds across a restart of the agent, because the
agent keeps nothing.

With a cursor, the agent finds each file again by its identity: under its
old name, or under another name in the same directory, which covers a
rotation while the client was away. Resume compares the same bytes as a
live read. This can detect a reused identity or a rewrite even when the
new log begins with the same header. A shorter file is reported
`truncated` and delivery starts over at zero. If the file cannot be found
or its checksum differs, the agent reports `lost` with the offset already
delivered so the client knows that bytes may be missing.

**What a client can rely on.** Following is made for files that are only
appended to. For such a file, a client that keeps to the cursors receives
every byte once and in order: through renames, through rotation by
renaming, through a broken connection and through a restart of the agent.
Order is per file identity. The agent can deliver bytes from a replacement
between chunks of the old file so a large drain cannot starve other logs.
Where the agent can tell that bytes may be missing, it says so, with
`truncated`, `lost` or a read `error`. What it cannot tell is listed under the
consequences. The one that a client has to act on is this: a file that held
a followed name only between two looks, or only while the client was away,
is not seen under that name. A client that must not miss such a file lets a
pattern match the names that rotation gives, `app.log*` and not `app.log`.
The agent then finds the file under its new name and delivers it whole.

**Quiet and ending.** While quiet, the agent repeats the cursor on the first
poll after the requested interval (15 seconds by default). This lets a
client detect a stalled stream. Scheduling and I/O can delay a poll
([ADR 0046](0046-live-stream-heartbeats.md)). A follow
response never ends normally. By default `once=true` delivers what is there and
ends normally, with a cursor; a client can so collect logs at intervals of
its own choosing, and the same holds for what it receives.

**One-shot collection at capacity.** If a drain frees slots, reconsider
matches skipped at the limit before committing the group. Use the names
and identities already observed. A replacement admitted at offset zero
then survives a disconnect before its first data frame. A different file
at the same path cannot account for the observed identity.

Report a capacity gap before the first affected cursor. One warning
covers an ongoing gap until all matches are accounted for. This includes
a replacement that disappears and a drain that still occupies the last
slot when the byte budget runs out. A later
pass may recover the file, but a client could disconnect at this cursor.
Deferring a warning across groups would leave no record of the risk.

Allow one extra pass per one-shot request to read newly admitted files.
Passes needed because of the byte budget do not spend this allowance.
After it is spent, a further rotation alone cannot extend collection.
Otherwise a succession of empty replacements could keep it running
indefinitely. Continuous following and end checkpoints use their own
discovery rules. See the [capacity measurements](../experiments/2026-12-follow-capacity.md).

**Starting at the end (Q94, LOG-2 to LOG-4).** A controller can establish
a position before triggering a sub-case in an application that appends
to existing logs. Request `GET /v1/follow` with the usual paths,
`once=true` and `start=end`. Reject `start=end` without `once=true` or
with a supplied cursor as 400 `invalid_request`. Omitting `start` keeps
ordinary follow and resume behavior.

Return the normal final cursor without sending historical data frames.
For each matched file record its identity, observed end and the usual
checksum of up to 256 bytes immediately before that position. No matches
is a valid empty baseline. Files are observed individually, so this is
not a simultaneous snapshot. Surface file errors so the caller can reject
an incomplete baseline.

Wait for normal completion and check for errors before triggering work.
Follow the same paths with the returned cursor and omit `start`.
Appends after the recorded position remain visible even if written
before resume. Newly discovered files, including replacements after
rotation, start at zero. The usual rotation, loss and truncation limits
apply. Reconnect from the last committed cursor. Taking another end
position could skip the message the controller is waiting for.

**Fairness and bounds (Q85).** One pass takes files in turn and starts
another read only while it has delivered less than 1 MiB of file data.
The last chunk can add up to 64 KiB. A group therefore carries at most
1,114,111 file bytes. JSON lines, including the cursor, take additional
space. A client skipping an unknown event still consumes the raw bytes
declared by `len` so the next read starts on a frame boundary.

## Alternatives considered
- **Consume all history before each independent observation.** This
  transfers the entire existing log to obtain a cursor. A continuous
  observer can reuse its cursor, but a new observer may have none.
- **Start at the end after triggering work.** An application can emit the
  message before the follow request arrives. Waiting for a one-shot
  cursor before triggering work avoids that race.
- **Splitting the final chunk at exactly 1 MiB.** Keeping a full read
  avoids a short read followed by another read for the remainder. The
  bound still lets clients budget for data held until the cursor arrives.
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
- **Checking the start as well on resume.** This adds a read and more
  cursor data for each file. It catches some earlier edits, but following
  assumes append-only files and cannot detect arbitrary edits.
- **Telling a rewritten file by its first bytes only**, compared at every
  look. One checksum would serve the cursor and the look. A log that begins
  with the same banner each time passes it after every rewrite, and so does
  any file on a resume that was delivered past its first 256 bytes and
  starts alike.
- **Telling a rewritten file by its modification time, or by a checksum of
  everything delivered.** The time comes from a clock that a system under
  test may set back, and two writes within its resolution look like one. A
  checksum of everything has to read the whole file again at every look.
- **Guessing the file that held a name in between from the other names in
  the directory.** Programs name their rotated files in different ways. A
  guess that is wrong misses the file or delivers one that nobody asked
  for. A pattern says it exactly, and the client knows its program.
- **Directory notifications to learn of a file that held a name in
  between.** They could report a second rotation between two looks. Nothing
  watches while no client follows, which is when several rotations are
  likely, so a client needs the pattern in any case.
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
- A file that was written anew is noticed unless it holds, at the place
  where delivery stood, the same bytes that were delivered last: up to 256
  of them, also on resume. A file of identical lines without time stamps
  can differ earlier and still pass.
- A file whose earlier content changes is delivered again from its start
  each time the change reaches the last 256 delivered bytes. A program that
  rewrites the end of its file with every entry, as one that keeps a
  closing tag there does, has the whole file delivered again for every
  entry. Following is not made for such files.
- A file that takes a followed name and loses it again between two looks
  is never seen under that name: after a second rotation within a quarter
  of a second, after looks that a slow client held up, and after any number
  of rotations while a client was away. The agent cannot know that the file
  existed, so it reports nothing. A pattern that matches the rotated names
  delivers the file. A first request with such a pattern delivers the older
  rotated files as well, and a rotation that compresses a file or moves it
  out of reach of the pattern still takes it away.
- Each look reads up to 256 bytes of every followed file again. It is the
  read that asks for new bytes, so a look makes no more calls than without
  the comparison.
- Rotation by copying and truncating, with a pattern that also matches the
  copy, delivers the content twice: once from the original and once from
  the copy. The copy is a new file to the file system. What the program
  appended after the agent's last look and before the truncation is gone
  with it.
- Bytes written to a rotated file after the new file took its name are not
  delivered. A program that rotates by renaming normally stops writing to
  the old file first.
- A file that is removed and whose content was not delivered before the
  agent's next look is still delivered, because the agent holds it open.
  When the agent did not hold it yet, the content is gone and nothing
  reports it; with a cursor that knew the file, it is reported `lost`.
- A file system that gives no stable identities, or that reuses one for a
  new file with the same bytes just before the offset, can mislead a
  resume. In that case delivery continues at the old offset.
- The cursor grows with the number of files, about 120 bytes per file
  before compression. With 256 files it is still a few kilobytes. It is
  sent as a query parameter, so a client or a proxy with a low limit on the
  length of a request line limits the number of files.
- On Windows 10 builds where a removed file keeps its name until the last
  handle is closed, the agent closes a removed file as soon as it has
  delivered it, and a new file with the same name can be created only then.
  This was not measured on Windows 10 (Q54).
