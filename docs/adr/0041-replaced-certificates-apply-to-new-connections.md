# 0041. Replaced certificates apply to new connections

- **Status:** accepted
- **Date:** 2026-12-12

## Context
Certificates are renewed by replacing the files, and the agent loads the new
ones without a restart (SEC-6, [ADR 0008](0008-mutual-tls.md)). TLS checks a
certificate once, in the handshake, so a replaced file by itself changes
only the connections opened afterwards.

[ADR 0038](0038-replaced-certificates-and-open-connections.md) went further
for the client CA: a timer over the files, a set of open connections, and a
check of each one against a new CA, so that a client whose CA was taken out
would lose the connections it holds. The review for excess
([review-2026-12-simplicity.md](../review-2026-12-simplicity.md), S18) and a
second opinion asked what that buys.

- Against a hostile client it buys nothing. Every client has full access
  ([ADR 0007](0007-every-authenticated-client-has-full-access.md)), and the
  agent usually runs with full permissions. Such a client could have started
  processes that outlive the agent by design (REL-4), or replaced the CA
  file itself. Closing its connection does not undo that; a reimage does.
- What is left is a controller that was removed and is still working, for
  example when a machine moves from one controller to another. An operator
  who replaces the CA file can restart the agent as well, and a restart no
  longer ends tracked processes (REL-4,
  [ADR 0040](0040-unit-file-keeps-runners-alive.md)).

The owner's need is renewal. Cutting a client off within seconds is not a
requirement.

## Decision
**The certificate, the key and the client CA are read from their files in
each handshake.** A replaced file therefore applies to every connection
opened from then on. There is no timer, and the agent does not go by a
file's modification time.

**Connections that are open stay as they are**, whichever file was replaced.

**A client is cut off by replacing the client CA file and then restarting
the agent.** The description of how the agent is operated says so. Clients
that still have access connect again and resume by offset, by cursor or by
repeating a wait.

**The agent does not offer TLS session resumption.** Every connection gets a
full handshake against the files as they are at that moment.

If any file cannot be loaded or the key and certificate do not match,
the agent refuses that handshake (Q74). The next handshake reads all
three files again, so correcting them restores service without a restart.

In developer mode there are no certificates and none of this applies.

## Alternatives considered
- Keeping the last usable files could continue to trust a CA that provisioning
  removed. Retrying inside a handshake would add a delay without knowing
  when the replacement will finish.
- **Checking each open connection against a new client CA (ADR 0038).** See
  the context: it does not remove a hostile client, and for a removed
  controller a restart does the same. It needs a timer, a set of open
  connections, and tests for a handshake that is under way during the
  change.
- **Closing every connection when the client CA changes.** It needs the
  same timer and the same set, and saves only the check itself. A changeover
  in which the file holds the old CA and the new one would break every wait
  and follow.
- **Checking the client certificate against the file on every request.**
  About 20 lines, with no timer and no set. A removed controller would be
  refused at its next request and not only after a restart. Not built: no
  requirement asks for it, every request would depend on reading the file,
  and a follow that is in progress would go on all the same. It is the
  first thing to add if machines are moved between controllers without a
  restart.
- **Offering session resumption.** The standard library checks a resumed
  session against the client CA in force, but that check is recent.
  Connections are kept open, so handshakes are rare and resumption would
  save little.

## Consequences
- **A client whose CA was taken out of the file keeps the connections it
  holds until the agent is restarted, and nothing shows that it has them.**
  A connection with no request in progress is closed by the idle limit; one
  that the client keeps in use stays. Whoever replaces a CA to remove a
  client has to restart the agent.
- A restart of the agent ends every connection, and no earlier TLS session
  can be resumed afterwards, so the restart is a complete cut.
- The agent keeps no set of open connections and runs no timer for
  certificates.
- In one development measurement, loading took less than a handshake.
  Measured outside the repository with Go 1.27.5 on macOS: 0.09 ms to
  0.52 ms for the three files, depending on the key type, against 0.93 ms
  for a handshake with client certificate. M5 records
  provisional hosted measurements. M4 repeats them on representative
  targets ([ADR 0044](0044-performance-measurements.md)).
- What is removed is a CA. A single client certificate cannot be removed
  while its CA stays in the file: there is no revocation list
  ([ADR 0008](0008-mutual-tls.md)).
- Not measured: that a restart of the agent leaves runners alive when a
  Windows service manager restarts it (Q47).
