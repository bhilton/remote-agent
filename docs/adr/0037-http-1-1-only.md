# 0037. The agent speaks HTTP/1.1 only

- **Status:** accepted
- **Date:** 2026-12-10

## Context
The agent serves an HTTP API ([ADR 0012](0012-http-api.md)), today as plain
HTTP/1.1 in developer mode. Mutual TLS comes next
([ADR 0008](0008-mutual-tls.md)). Go's HTTP server offers HTTP/2 by itself
as soon as it serves TLS, so the choice between the two versions has to be
made before TLS is built, or it is made by default.

On HTTP/1.1 a connection carries one request at a time. On HTTP/2 it
carries many at once. Two parts of the agent are built on the first:

- **The limit on open connections**
  ([ADR 0035](0035-limits-on-connections.md)). A wait and a follow each hold
  a connection for as long as they last, so `connections.max_open` is also
  the limit on how many of them there are. With many requests on one
  connection it would bound neither.
- **The stall guard** (`internal/server/stall.go`). It ends a transfer in
  which no byte moves, by setting a deadline on the connection for each read
  and each write. Its rules follow from how the HTTP/1 server uses those
  deadlines, and each has a test. On HTTP/2 a deadline belongs to one
  request of a connection, and a response that is cut is a request that is
  reset while the connection stays open. Each rule would have to be worked
  out and tested again.

No requirement asks for HTTP/2. What it offers is many requests on one
connection. The agent serves a few clients that run a few processes at a
time.

## Decision
The agent speaks HTTP/1.1 only, in developer mode and under TLS.

- In the TLS handshake the agent agrees to `http/1.1` and never to `h2`. A
  client that offers both gets HTTP/1.1.
- A client that accepts only HTTP/2 cannot use the agent.
- An acceptance case connects under TLS, offers both, and checks that the
  connection speaks HTTP/1.1. Without it, a change to how the server is
  built could bring HTTP/2 back unnoticed, because Go offers it by default.

## Alternatives considered
- **HTTP/2 with a limit on the requests of one connection, and a stall
  guard checked against it.** It is the version of this decision that
  keeps both protections. It adds a second limit and a second set of guard
  rules in the milestone that also adds TLS, for a benefit nobody has asked
  for.
- **HTTP/2 with one limit on requests in progress in place of the limit on
  connections.** A connection would then cost the agent memory and a file
  descriptor without counting against anything, which is what ADR 0035 set
  out to end.
- **Go's default: offer HTTP/2 and change nothing else.** The limit on
  connections would stop limiting waits and follows, and the stall guard
  would run against a server it was not written or tested for.

## Consequences
- ADR 0035 holds as written: one connection, one request, and
  `connections.max_open` bounds waits and follows.
- The stall guard and its tests stay as they are.
- A client that wants several waits or follows at once opens a connection
  for each, with a TLS handshake for each. For the number of clients the
  agent serves, that cost is small.
- A response that is cut looks the same to a client in developer mode and
  under TLS: the connection is closed. What the acceptance suite shows about
  broken transfers in one mode holds in the other.
- The version is agreed in the handshake, so offering HTTP/2 later would
  break no client that speaks HTTP/1.1. It needs a new decision that covers
  the limit on connections and the stall guard.
