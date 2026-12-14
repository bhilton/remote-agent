# 0045. Exercise the HTTP contract with a standalone Python controller

- **Status:** accepted
- **Date:** 2026-12-13

## Context
The first controller speaks Python (ADR 0012). The Go client and the agent
can agree on something a second implementation cannot use. M6 needs a
workload that exposes those differences before deciding Q35.

## Decision
Run `examples/controller/controller.py` independently against an HTTPS
agent. Only the harness knows how to start the agent or provision tests.
Use Python 3.14 or later and a locked, non-package uv project. Synchronous
urllib3 provides connection reuse, streaming and separate connect and read
timeouts. One command needs no concurrent requests. Disable automatic
retries and redirects so only the operation can decide what is safe.

Use cryptography to parse every certificate in the supplied agent CA
bundle. Require complete PEM blocks separated only by whitespace, each
with CA basic constraints. Load those same validated bytes into a fresh
client SSL context without system roots. Require certificate verification,
including validity, and disable only hostname matching in both the context
and urllib3 (ADR 0008). Present the supplied client chain and unencrypted
key. A bad credential fails without prompting.

For PROC-1, PROC-2, PROC-3, PROC-9 and PROC-12, submit an argument list
with a fresh request ID and separate capture. Ask for completion and inline
output on start and on subsequent lookups (ADR 0043). Wait 60 seconds at a
time until finished. Use a 15 second connect timeout and 90 seconds between
response reads so an ordinary wait can finish. There is no overall command
deadline. Repeat an uncertain start once with the identical body if the
response is lost. Both 201 and 200 are successes. This relies on the agent
retaining the record (ADR 0027). Never repeat a TLS rejection, HTTP error,
invalid response, failed lookup or output read.

Reserve a new local results directory before submitting anything. An
existing directory may contain evidence from another run. Write the final
decoded prefixes to separate binary files and stream any remainder from
each decoded length. Retain partial files and report incomplete retrieval.
Cancellation closes local connections and leaves the remote process alone.
The [command interface](../../examples/controller/README.md) separates
controller failures from remote outcomes and retains full Windows exit codes.

## Alternatives considered
- The standard HTTP client would require managing connections and distinct
  timeouts by hand. The standard SSL loader can accept garbage alongside
  valid certificates and does not expose each certificate's CA flag.
- Starting with a generated client or SDK would settle an interface before
  learning which operations need shared handling. A second acceptance
  harness would duplicate native process and certificate setup.

## Consequences
Run the exercise in hosted CI alongside the Go suite (ADR 0022). Record
API gaps as open questions in the design before building on the affected
operation. Q35 stays open until the workload includes live output and logs,
file transfers and recovery from an agent restart.
