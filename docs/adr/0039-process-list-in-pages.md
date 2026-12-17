# 0039. The list of processes comes in pages

- **Status:** accepted
- **Date:** 2026-12-10

## Context
`GET /v1/processes` returned every process the agent has records of
([ADR 0027](0027-start-requests.md)), and loaded every record to do it. The
records of a finished process stay for 30 days unless the configuration says
otherwise ([ADR 0030](0030-removing-processes.md)), so the list grows with
everything a machine ran in a month.

The review after M3 measured it: about 62 µs and 430 bytes for each record,
so 5,000 records took 0.3 s and 2.1 MB, and twenty lists at the same time
raised the agent from 40 MB to 370 MB. A filter did not reduce the work,
because every record is read before the filter sees it.

Two processes with 9 MiB labels each already exceed 16 MiB together.
A single accepted request can produce a response larger than its body
once the agent adds metadata and escapes strings.

No client depends on the list yet. Once one does, a limit cannot be added
without breaking it: a client that takes one answer for the whole list
would silently see a part.

The agent keeps no process state in memory and reads the records for every
request ([ADR 0009](0009-per-process-runner.md)). That stays.

## Decision
**A list is answered in pages.** A request names how many processes it
wants at most, and where to go on:

- `limit` is a whole number from 1 to 1000. A request without it gets 100.
  There is no value for "all".
- `after` is a process ID. The answer holds only processes whose ID sorts
  after it. The ID does not have to be that of a process the agent has: it
  is a position, and stays one when its process is removed.
- A value that is neither is refused with status 400 and the code
  `invalid_request`.

The order is the one of ADR 0027: oldest first, which is the order of the
IDs. `state` and `label` narrow the list as before.

**The answer says whether there is more.** Beside `processes` it carries
`next` when the agent has directories left to visit. `next`
is the ID to send as `after` in the next request. An answer without `next`
is the end of the list.

**A page can be short.** The agent looks at no more than 1,000 records for
one request. When a filter leaves most of them out, the page holds fewer
processes than `limit`, or none, and still carries `next`. Only an answer
without `next` ends the list. The continuation can name a process that the
filter left out.

**Encoded size.** A page fits in 16 MiB including delimiters, any
`next` and the final newline. A process that needs more gets a page to
itself, up to 50 MiB. This lets a walk progress even with large records.
Count a match deferred for space against the 1,000 records examined.
Leave `next` at the preceding directory, including any filtered or
unreadable directory already passed. Advancing past the deferred match
would lose it. Apply the budget during the scan so the agent need not
hold a thousand large records. These limits are fixed.

**One process.** Start, lookup, stop and single-process pages share a
50 MiB encoded ceiling. Encode process responses without HTML escaping.
This keeps literal `<`, `>` and `&` at one byte each. Record encoding and
request fingerprints stay independent of HTTP presentation.

- The echoed argument list, working directory, labels and request ID
  share the 16 MiB start body. Allow 48 MiB in total. The JSON decoder
  can replace each malformed byte with three UTF-8 bytes. Line and
  paragraph separators expand from three bytes to six. Escaped control
  characters already occupied escape sequences in the request.
- A launch error can repeat a long program name. Return up to 64 KiB of
  UTF-8 diagnostic text, preserving the beginning and end with a visible
  omission marker within that budget. Keep the full diagnostic on disk.
  Even six bytes per input byte cost at most 384 KiB here.
- Two optional output prefixes cost at most 174,768 base64 bytes
  (ADR 0043). Allow 1 MiB for the encoded absolute script path and
  64 KiB for fixed fields and framing. These are sizing allowances.
  The actual encoded total decides whether a response fits.

If a record cannot fit on its own, return 500 `internal` with a diagnostic.
Never silently skip it. A failed response does not undo a start (ADR 0027).

**What a walk through the pages shows.** A list is not a picture of one
moment: each request reads the records as they are then.

- A process is never shown twice.
- A process that is removed during the walk is not shown if the walk had
  not reached it.
- A process that is accepted during the walk comes last and is shown,
  because its ID sorts after every other (see below).
- With a filter, a process is judged when the agent looks at it. A walk
  with `state=running` does not show a process that began to run after the
  walk had passed it. A deferred match is checked again on the next
  request because its state may have changed.

**A new ID sorts after every ID in the store.** The time part of an ID
comes from the clock, and a system under test can set its clock back
([ADR 0023](0023-boot-identity-and-boot-mode.md)). Within one run of the
agent the ID generator already moves the time part on when the clock does
not. From now on it also starts where the store ends: at start, the agent
continues after the newest ID among the process directories, whether or not
their records can be read. Without this, an agent that is restarted after
the clock was set back gives new processes IDs that sort before the older
ones. The list would no longer be oldest first, and a client that continues
with `after` would never be shown those processes.

The time part of an ID is therefore the time of acceptance, or just past
the newest ID in the store when the clock is behind it. `accepted_at` is
the field that holds the time.

**The Go client** has a call for one page, and keeps the call that returns
every process, which walks the pages. It accepts up to
50 MiB for successful process and process list responses. Other bounded
JSON replies retain their 16 MiB limit. Reading one extra byte detects
overflow before decoding a partial document. An oversized HTTP error
keeps its status in the client error with a size diagnostic.

## Alternatives considered
- **Raise only the client limit.** Even 1,000 modest labels can exceed
  that limit. A byte budget also bounds the page assembled by the agent.
- **Shrink accepted metadata.** This would restrict commands and leave
  large retained records inaccessible.
- **A limit only for a client that asks.** A request without `limit` would
  return everything, as before. The client that never asks is the one that
  the limit is for.
- **A position that the client cannot read**, as the follow cursor is
  ([ADR 0033](0033-following-files.md)). It would leave the agent free to
  change what a position is. A process ID can be typed by hand, needs no
  version, and also answers "what is new since the process I know".
- **A position by count**, such as `offset=200`. Every removal before the
  position moves what it points at, so a walk would skip processes. Removal
  by age happens without the client doing anything.
- **Full pages always**, by reading on until `limit` processes match. One
  request with a filter that matches rarely would read every record: about
  2.5 s for 40,000, by the measurement above. A client would also come to
  rely on a short page being the last, and the bound could not be added
  later.
- **Newest first.** It is what a person who looks at an agent by hand wants
  to see. `after` and the existing contract both go by the order of
  acceptance. A second order can be added as a parameter without breaking
  a client; the default cannot be changed later.
- **A total in the answer.** It needs every record read, which is the cost
  this decision removes.
- **An index of processes in memory or on disk.** It would make a filter
  cheap. The agent would then keep process state apart from the records,
  and the two would have to be kept in step across a crash
  ([ADR 0009](0009-per-process-runner.md)). Nothing asks for it yet.
- **A record of the newest ID ever given**, so that the ID order also
  survives the removal of the newest processes. One more file to write
  safely at every start, for the case described under "Consequences".

## Consequences
- A client must follow `next` to see every process. One that reads a
  single answer sees at most 100.
- One request loads at most 1,000 records: about 60 ms and 430 KB by the
  review's measurement. The records a list holds in memory no longer grow
  with the number of processes.
- The agent still reads the names of all process directories for each
  request, to find the position. Names are cheap beside records, but their
  cost in time and memory grows with the number of processes and has not
  been measured. A walk through every page reads them once for each page.
  It belongs to the measurements behind the PERF-1 targets.
- A filter that matches rarely costs a client many requests: 40 for 40,000
  records. Each of them is bounded.
- The first page holds the oldest processes, which are seldom the ones a
  person is looking for. `state` and `label` are the way to the ones that
  matter, and a client knows the ID of every process it started.
- A client can ask for what is new by sending the newest ID it knows as
  `after`. That goes wrong in one case: the newest processes of the store
  were removed, and the agent was then restarted with a clock behind them.
  A new ID can then sort before the one the client holds, and the client
  is not shown that process. A walk from the start shows it.
- The limit and the bound are the first numbers for the list. The PERF-1
  measurements on Linux and Windows may change them. The largest `limit`
  can be raised at any time. It cannot be lowered once a client is
  released: the Go client asks for pages of the largest size, and an agent
  refuses a limit above its own.
