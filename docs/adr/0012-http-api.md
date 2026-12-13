# 0012. The protocol is a versioned HTTP API

- **Status:** accepted
- **Date:** 2026-12-06

## Context
Remote systems start and control processes, follow logs with resilience to
network interruptions (LOG-3), read and write files of any size (FILE-1), and
push agent updates (OPS-2). Most of this traffic is bytes addressed by
position in a file. The first client is written in Python. The contract must
be testable by an acceptance suite (QA-1) and stay compatible across agent
versions.

## Decision
The agent serves a versioned HTTP API (paths under `/v1`).
- Control requests and responses use JSON.
- File content is transferred as plain bytes with standard HTTP semantics:
  ranged reads, uploads, and checksums.
- Following a log is a ranged read that stays open and delivers bytes as they
  are appended. The client resumes after an interruption by asking again from
  the last byte offset it received.
- Changes in a followed set of files (a file appears, rotates or is truncated)
  are delivered as a stream of small JSON events.
- The agent speaks HTTP/1.1, in developer mode and under TLS
  ([ADR 0037](0037-http-1-1-only.md)).
- When the operating system reports a full disk to a request handler,
  the agent answers 500 `disk_full`. This covers both the agent's state
  and files named by a client. A failure with no specific code is
  500 `internal`. In both cases the agent logs the error and returns
  its text in the message, even if the log cannot be written. The
  text can include paths in the state location. Clients branch on the
  code because the wording can vary by operating system.
- The API is described in an OpenAPI document, which the acceptance suite
  tests against.

## Alternatives considered
- **Use HTTP 507 for a full disk.** Clients already distinguish failures
  by code. Keeping 500 preserves how clients handle a failed request
  while letting a controller recognize when it needs to free space.
- **Give the reason only in the log.** Every client can already read the
  log (CONN-4, FILE-1). Returning the error lets the caller diagnose a
  failed start even when the disk is too full to write the log.
- **gRPC.** Typed contract and generated clients, but file transfer, resume by
  offset and integrity checks would all have to be designed on top of message
  streams, while HTTP already defines them. It also adds a large dependency on
  both sides and cannot be exercised with ordinary HTTP tools.
- **A custom protocol over WebSocket.** Everything would have to be invented
  and documented from scratch.

## Consequences
- The server needs only the Go standard library. A client needs only an HTTP
  library.
- Any HTTP tool can be used to explore and debug an agent.
- Resume is simple because the client only has to remember a byte offset.
- There is no generated, typed client. The OpenAPI document and the acceptance
  suite carry the contract.
- HTTP has no natural two-way stream. Interactive input to a process is not a
  requirement, so none is needed.
- Compatibility rule: within `/v1`, fields and endpoints are only added, never
  removed or changed in meaning.
