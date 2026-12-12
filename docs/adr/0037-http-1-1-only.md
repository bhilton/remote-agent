# 0037. The agent speaks HTTP/1.1 only

- **Status:** accepted
- **Date:** 2026-12-10

## Context
The agent serves an HTTP API ([ADR 0012](0012-http-api.md)), today as plain
HTTP/1.1 in developer mode. Mutual TLS comes next
([ADR 0008](0008-mutual-tls.md)). Go's HTTP server offers HTTP/2 by itself
as soon as it serves TLS, so the choice between the two versions has to be
made before TLS is built, or it is made by default.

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
as promised ([ADR 0022](0022-acceptance-harness.md)). It runs in developer
mode today. It is to run under TLS as well, but the cases that need
developer mode, such as the simulated reboot, will run nowhere else. With
two versions, what the suite shows in developer mode would be shown for a
version that an agent on a network does not speak.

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
- Developer mode and TLS speak one version, so what the acceptance suite
  shows in one mode holds in the other. A response that is cut looks the
  same to a client in both: the connection is closed.
- A client that wants several waits or follows at once opens a connection
  for each, with a TLS handshake for each. For the number of clients the
  agent serves, that cost is small.
- The version is agreed in the handshake, so offering HTTP/2 later would
  break no client that speaks HTTP/1.1. It needs a new decision, and the
  suite would then have to show the long requests under both versions.
