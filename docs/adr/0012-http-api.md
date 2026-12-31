# 0012. The protocol is a versioned HTTP API

- **Status:** accepted
- **Date:** 2026-12-06

## Context
Remote systems need to start and control processes, follow logs with resilience to
network interruptions (LOG-3), read and write files of any size (FILE-1), and
support [planned updates](0013-self-update.md) (OPS-2). Most traffic
consists of bytes addressed by position in a file. Go and Python clients
use the same API. The contract must
be testable by an acceptance suite (QA-1) and stay compatible across agent
versions.

## Decision
The agent serves a versioned HTTP API (paths under `/v1`).
- Control requests and responses use JSON.
- Read regular files by byte offset. A plain download also accepts one
  HTTP `Range` in place of an offset. Uploads create or replace a file and
  return its checksum. Restart an interrupted tar archive from the beginning
  or download individual files for resume ([ADR 0032](0032-file-access.md)).
- Resume captured output at the starting offset plus the output bytes
  retained. Output is raw unless the client requests heartbeats while
  following. Then count only payload bytes from complete data frames
  ([ADR 0046](0046-live-stream-heartbeats.md)).
- A followed file read breaks on detected rotation. To track log
  files across rotation, use `/v1/follow`. JSON lines describe events and
  precede raw data payloads. Commit each group with its opaque cursor and
  resume from that cursor ([ADR 0033](0033-following-files.md)).
- The agent speaks HTTP/1.1, in developer mode and under TLS
  ([ADR 0037](0037-http-1-1-only.md)).
- When the operating system reports a full disk to a request handler,
  the agent answers 500 `disk_full`. This covers both the agent's state
  and files named by a client. A failure with no specific code is
  500 `internal`. In both cases the agent logs the error and returns
  its text in the message, even if the log cannot be written. The
  text can include paths in the state location. Clients branch on the
  code because the wording can vary by operating system.
- The acceptance suite checks responses against the
  [OpenAPI contract](../../api/openapi.yaml).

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
- The agent's HTTP transport needs only the Go standard library.
- Ordinary HTTP tools can exercise developer mode. Production requests
  require [mutual TLS](0008-mutual-tls.md) and compatible certificate checks.
- The Go and Python clients are handwritten. The OpenAPI document and
  acceptance suite carry the contract.
- HTTP has no natural two-way stream. Interactive input to a process is not a
  requirement, so none is needed.
- Compatibility rule: within `/v1`, fields and endpoints are only added, never
  removed or changed in meaning.
