# Following a renamed log during reconnect

At `abf1edb` on macOS, a reconnect before a replacement appeared
silently dropped later appends to a log that the agent had already found.
This broke LOG-3 and LOG-4.

## Reproduction

A disposable acceptance test used the public Go client against the running
agent. The steps use cursor boundaries so the test needs no timed sleeps.

1. Write `first` to `app.log`. Follow that path continuously. Collect the
   same bytes separately with a one-shot request and save its cursor.
2. Rename the file to `app.log.1` in the same directory. Leave `app.log` vacant.
3. Resume from the saved cursor on a second stream. Read through the first
   cursor. Also collect once from the saved cursor and keep this new cursor.
4. Append `tail` to `app.log.1`. Wait for the uninterrupted stream to
   deliver it. Collect once from each saved cursor independently.
5. Write `next` to a new `app.log` and read both streams through those bytes.

Five repetitions in developer mode and five with mutual TLS all gave
the same result.

| Reader | Observed result |
| --- | --- |
| Uninterrupted | Delivered `firsttail`, reported rotation at 9 and delivered `next`. |
| Resumed during the gap | Reported `found` and `rotated` at 5 before the append, then delivered only `next`. |
| One-shot from the gap cursor after the append | No file events or data. |
| One-shot from the original cursor after the append | Delivered `tail` and reported rotation at 9 while the old name was still vacant. |

Neither affected reader reported loss, truncation or a read error.
With `app.log*` both names matched and the resumed readers received
`tail` in both modes. The existing `TestFollowResumesFromACursor` also
passed in both modes. It creates the replacement before resuming.

## Cause at the tested revision

At [abf1edb](https://github.com/bhilton/remote-agent/blob/abf1edb4c3bc1ae9c7f5d09dede032ae90afaff6/internal/follow/look.go#L212-L216),
`resumeFile` recovered the identity under a nonmatching name and marked
the file as rotated before checking for a replacement. At EOF the reader
dropped the handle and the next cursor omitted the position. All appends
preceded replacement, and the agent knew the file throughout.

## Duplicate delivery while draining

A package test on the same checkout followed `*.log`, consumed five bytes
from `a.log`, renamed it to `a.tmp`, appended 1 MiB plus 123 bytes and
created a four-byte replacement. After one pass it renamed `a.tmp` to
`b.log`. The next pass delivered the remaining 123 bytes and the replacement,
then retired the original file. Later passes delivered the original
1,048,704 bytes again under a new file number. The name check had skipped
the draining file even though its identity matched again.

## Verification

With the fix, the resumed stream and both one-shot readers delivered
`tail` in both modes. Both streams reported rotation at byte 9.
The second probe reported a rename, delivered the 123 remaining bytes
and the four replacement bytes, and delivered no data in three more passes.

Under [ADR 0033](../adr/0033-following-files.md), a vacant name alone
does not start a rotation.
[TestFollowResumesBeforeReplacement](../../acceptance/follow_test.go)
checks that the resumed stream and a one-shot reader using a gap cursor
receive only `tail` from the original file.
[TestRotationCancelledWhenFileMatchesAgain](../../internal/follow/rotation_test.go)
checks that a draining file observed under a matching name before
`rotated` keeps its number and offset.
