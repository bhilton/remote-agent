# 0038. Replaced certificates and open connections

- **Status:** superseded by [0041](0041-replaced-certificates-apply-to-new-connections.md)
- **Date:** 2026-12-10

## Context
Certificates are renewed by replacing the files, and the agent loads the new
ones without a restart (SEC-6, [ADR 0008](0008-mutual-tls.md)). The files
are the agent's own certificate, its private key, and the CA certificate
that client certificates must chain to.

TLS checks a certificate once, in the handshake. Left at that, a replaced
file changes only the connections that are opened afterwards.

For the client CA that is not enough. Authentication is the only access
boundary: every client that gets through it has full access
([ADR 0007](0007-every-authenticated-client-has-full-access.md)). And
nothing ends a connection that a client keeps in use:

- A follow never ends ([ADR 0033](0033-following-files.md)).
- The idle limit closes a connection only while no request is in progress
  on it ([ADR 0035](0035-limits-on-connections.md)). A client that sends
  its next request in time keeps its connection for as long as it likes.

So a client whose CA has been taken out of the file would keep full access
over a connection it already has, until the agent is restarted. Nothing
would show that it still had it.

## Decision
**The agent notices replaced files by itself.** It looks at the three files
at a fixed interval of a few seconds and loads them when their content has
changed. It does not wait for a client to connect, and it does not go by a
file's modification time.

**A new certificate and key for the agent are used for every handshake from
then on.** Connections that are open stay as they are.

**A new client CA is used for every handshake from then on, and every open
connection is checked against it.**

- The check is the one a new connection would get at that moment, applied
  to the client certificate the connection was opened with.
- A connection that would be refused now is closed at once, in the middle
  of a request if there is one.
- A connection that would be accepted is not touched.

**No connection gets past the new CA on the strength of the old one.** Two
cases need care and each gets a test:

- A connection whose handshake is under way while the file is replaced is
  either checked against the new CA in its handshake, or closed by the
  check of open connections.
- TLS lets a client resume an earlier session without presenting its
  certificate again. A connection opened that way is held to the CA in
  force like any other. If that cannot be shown, the agent does not offer
  resumption.

**The agent writes to its log** when it loads replaced files, and for each
connection it closes.

In developer mode there are no certificates and none of this applies.

## Alternatives considered
- **Renewal only: replaced files apply to new connections, and a client is
  cut off by replacing the CA and then restarting the agent.** The least
  code. The file would then say who may open a connection, and a second
  step would decide who has access. Forgetting that step leaves a removed
  client in control, with nothing to show it.
- **Closing every connection whenever the client CA changes.** Simpler than
  checking each one. A routine changeover, in which the file holds the old
  CA and the new one for a while, would break every wait and follow of
  clients that did nothing wrong.
- **Loading the files when a client connects.** No timer. An agent to which
  nobody new connects would never load a replaced CA, so the connections
  that are open would never be checked.
- **Going by the modification time of the files.** It comes from the clock,
  which a system under test can set back
  ([ADR 0023](0023-boot-identity-and-boot-mode.md)). The files are small,
  and reading them costs little.
- **Operating system file notifications.** They differ by operating system
  and by file system, and can be lost, so a look at an interval would be
  needed beside them anyway. This is the reasoning of
  [ADR 0033](0033-following-files.md).
- **A request or a signal that tells the agent to load the files.**
  Provisioning would need a second step after placing the files, and the
  request would have to be authenticated by the certificates that are being
  replaced.
- **A limit on how long a connection may stay open**, so that every client
  goes through a handshake again from time to time. It would break every
  follow and every long wait at that limit, and a removed client would keep
  access until then.

## Consequences
- From the moment the agent has loaded a client CA file, the file states
  who has access. That moment is at most one interval after the file was
  replaced.
- The agent keeps the set of open connections together with the client
  certificate of each. It already wraps every connection to count it
  ([ADR 0035](0035-limits-on-connections.md)).
- Renewing certificates under the same CA closes nothing. Neither does a
  changeover in which the file holds the old CA and the new one. Taking the
  old CA out of the file closes the connections of the clients that have
  not changed over.
- A client whose connection is closed sees a connection that broke, as
  after any network failure. One that still has access connects again and
  resumes by offset or by cursor. One that does not is refused in the
  handshake.
- Closing a connection undoes nothing the client did. A process it started
  keeps running, and a request that was in progress may have taken effect:
  a start request is recorded before anything runs
  ([ADR 0027](0027-start-requests.md)). An upload that was in progress
  leaves the file as it was ([ADR 0032](0032-file-access.md)).
- What is removed is a CA. A single client certificate cannot be removed
  while its CA stays in the file: there is no revocation list
  ([ADR 0008](0008-mutual-tls.md)).
- An open connection is looked at only when the client CA is replaced. A
  client certificate that reaches the end of its validity period while its
  connection is open does not end the connection.
- Whether the check of a client certificate includes its validity period at
  all is open: the clock it would be compared with is the one of the system
  under test (Q73).
- What the agent does with a replaced file that it cannot load, how it
  treats a certificate and a key that are replaced one after the other, and
  the length of the interval are open (Q74).
