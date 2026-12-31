# 0037. The agent speaks HTTP/1.1 only

- **Status:** accepted
- **Date:** 2026-12-10

## Context
The agent serves its [HTTP API](0012-http-api.md) over plain HTTP in
developer mode and [mutual TLS](0008-mutual-tls.md) in production.
Go's HTTP server offers HTTP/2 by default under TLS.

Left to that default the agent would speak two versions. In developer
mode it serves plain HTTP, where Go's server speaks HTTP/1.1 and nothing
else unless it is configured to. Under TLS it would speak HTTP/2 with every
client that offers it. The two differ in what the long requests of this API
rest on. On HTTP/1.1 a connection carries one request at a time, a response
that breaks off is a connection that closes, and a client that goes away is
noticed on its connection. On HTTP/2 a connection carries many requests, a
response that breaks off is one request that is reset while the connection
stays open, and each request has its own flow control.

The acceptance suite is what shows that transfers, waits and follows behave
as promised ([ADR 0022](0022-acceptance-harness.md)). It exercises both
modes, but some cases, such as simulated reboot, require developer mode.
With two versions, those tests would leave HTTP/2 behaviour unchecked.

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
- **Go's default: HTTP/2 under TLS for a client that offers it, HTTP/1.1 in
  developer mode.** It costs nothing to build. Every case about a transfer,
  a wait or a follow would have to run in both modes to say anything about
  both versions, and the cases that need developer mode could not. A
  difference between the versions would show first on a real machine.

## Consequences
- Both modes use the same HTTP framing. In either mode an interrupted
  response closes the connection. Tests still cover transport differences
  such as TLS authentication.
- A client that wants several waits or follows at once opens a connection
  for each, with a TLS handshake for each. For the number of clients the
  agent serves, that cost is small.
- The version is agreed in the handshake, so offering HTTP/2 later would
  break no client that speaks HTTP/1.1. It needs a new decision, and the
  suite would then have to show the long requests under both versions.
