# Qualifying a release for retained state

Use this checklist before deploying an agent whose records or saved log
cursors must survive replacement. The
[M7 entry](plan.md#m7-real-machines-and-the-launcher) records when the
[compatibility commitment](adr/0021-repository-layout-and-client.md#state-across-releases-q675c)
starts. Disposable test installations can use development formats.

## Before the first deployment

1. Select the immutable controller pin and its exact source revision.
   Use the [verified release files](release.md#verify-publication) and
   a clean checkout of that revision. Keep the producer fixed while
   reviewing fixture changes separately.
2. Generate [process records](../acceptance/testdata/processes/README.md)
   with the qualified native agent on a matching Linux or Windows host.
   On Linux, give a private copy execute permission if needed.
   Generate [Unix and Windows cursors](../internal/follow/testdata/compatibility/README.md)
   with the encoder built from the same revision. Use fresh directories named
   for the release. Keep original bytes and independent expectations.
3. Review both sets against the selected version and revision. Check the
   requests, replay behavior, outcomes, output, file identities, offsets
   and checksums. Exclude secrets, real host identifiers and paths from
   the producer machine.
   Reject incomplete or mismatched sets. Fix the producer or generation
   procedure and generate fresh candidates if necessary.
4. Add both directories in a reviewable change. In a separate checkout
   of the exact candidate revision, add only the new fixture directories.
   Run the full suite there on Windows x86-64 and Ubuntu x86-64 and ARM64.
   A newer reader on the main branch could hide a candidate failure.
   Verify that the new generation runs on each platform. For a local
   check of the readers, run

   ```sh
   go test -count=1 -v ./acceptance -run '^TestProcessCompatibility$'
   go test -count=1 -v ./internal/follow -run '^TestReadHistoricalCursors$'
   ```

5. Before rollout, check off the M7 entry and record the pin, revision,
   process and cursor format versions, both fixture paths and links to
   passing results. Merge the reviewed evidence before deploying the
   qualified binary. A different candidate requires its own checks.

## Before each later deployment

For each new pin, repeat steps 1–4 and merge the reviewed evidence
before deployment. Reuse the saved sets for an existing pin. Check
that all earlier deployed sets are present and unchanged. Add a new
generation for each new release even if the format stays the same.
Keep the first deployment entry as the permanent record of when
compatibility began.

Historical fixtures exercise the current reader. For the reverse
direction, qualify the actual previous and proposed controller pins
A → B → A, including skipped releases ([M8](plan.md#m8-self-update),
[ADR 0013](adr/0013-self-update.md)). Switch only when idle. On each
build, finish work and save a cursor. After each switch and restart,
verify retained outcomes, request replay without another execution,
and resume on the same logs without repeating or skipping appended
bytes. Keep the cursor A reissues after rollback. Check that B can
resume from it on the same logs after another append, since A may
discard unfamiliar fields ([ADR 0033](adr/0033-following-files.md)).
Block rollout if any check fails.

## Linux cgroup ownership

Before the first deployment and for each new pin, record the ownership
format and test the [release handoff](adr/0052-linux-cgroup-recovery.md).
Include sanitized managed and released records in the compatibility
evidence. Use disposable identities for decoder tests. Never replay a
saved identity against live command groups.

On a delegated Ubuntu host, let a command exit with `keep`, confirm
release, delete its history and keep the helper alive. Verify that each
replacement preserves the helper and its ownership record through
A → B → A. Repeat with a helper released by B before rollback. Let
the helpers exit and verify that A reclaims the empty groups and their
records with process expiry disabled. Confirm that an unreadable or
unsupported managed record prevents history removal.
