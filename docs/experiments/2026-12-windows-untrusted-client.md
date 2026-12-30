# Untrusted client diagnostics on Windows Server 2022

2026-12-30 UTC. SEC-1, SEC-7 and
[communication failures](../adr/0054-python-client.md#communication-failures-q873c1).

## Failure

The [first push run](https://github.com/bhilton/remote-agent/actions/runs/52836124731/job/163557794597)
at `92ccbb3` failed in `TestPythonClient/controller/commands/untrusted-client`.
The [case](../../acceptance/controller_test.go) requires exit 2, no command
marker and a diagnostic containing `tls` or `connectionreseterror`, ignoring
case. It restores the trusted client identity and runs a command against
the same agent. Only the diagnostic assertion failed. The controller
reported `ConnectionAbortedError(10053)` and an unknown submission outcome.
The [retry](https://github.com/bhilton/remote-agent/actions/runs/52836124731/job/163561702072)
passed at the same revision.

## Why the diagnostic varies

The harness obtains the serving instance with trusted credentials. It
then supplies that instance to a new controller process with a client
certificate signed by the agent CA. The agent requires a certificate
signed by the separate client CA. The controller can attempt a submission
directly because the harness already supplied the instance.

In Go 1.27.5, `crypto/tls/handshake_server_tls13.go` sends and flushes
the server Finished message before reading the client certificate. The
client can finish its side of the handshake and begin HTTP writes while
the server verifies the client. For an unknown issuer the server attempts
an unknown-CA alert and fails the handshake before HTTP dispatch.
The client can encounter a socket failure during a write before it
reads the alert. urllib3 sends headers and body separately.

The [Python transport](../../python/src/remote_agent/_transport.py)
unwraps urllib3 protocol errors. It classifies lost connections, including
resets and aborts, as transient. An explicit TLS alert ends recovery.
The [example controller](../../examples/controller/processes.py) retries
transient failures with the original request within the test's three-second
budget. It reports selected failures, so one printed reset or TLS alert
can satisfy the assertion even when another attempt reported an abort.
An abort alone cannot tell the controller whether the command ran.

## Hosted experiments

Both runs used Windows Server 2022, CPython 3.14.11, OpenSSL 3.5.10,
the installed development wheel and synthetic loopback credentials.
The probe revisions contain the workflow and test instrumentation.
The shipped agent, Python package and controller sources were unchanged.

- [Ordinary timing](https://github.com/bhilton/remote-agent/actions/runs/52838719159/job/163566607133)
  at `0f74171`. All 20 controller cases passed. Two printed error 10053
  alongside an accepted diagnostic. The agent logged 75 unknown-authority
  rejections across the 20 cases, including retries.
- [Delayed first write](https://github.com/bhilton/remote-agent/actions/runs/52839282612/job/163568508787)
  at `e558d65`. A wrapper waited 10 ms before sending POST headers and
  logged the failing write phase and error number. All five controller
  cases failed the original text assertion. Each recorded four body
  write failures with error 10053 and four unknown-authority rejections.
  Each returned exit 2, left the command marker absent and retained the
  same process IDs across the refusal. Each trusted follow-up succeeded.

A separate probe used the wheel's TLS context on fresh sockets with
the same credential arrangement. It sent headers and an empty JSON
object in separate writes, except in the read-only control. Results
below are from the second run, with 100 connections per row.

| Client behavior | First observed failure | Count |
| --- | --- | --- |
| TLS capped at 1.2 | Unknown-CA alert during handshake | 100 |
| TLS 1.3, write immediately | Unknown-CA alert on read | 100 |
| TLS 1.3, wait 10 ms before headers | Connection aborted, 10053, on body write | 100 |
| TLS 1.3, read before writing anything | Unknown-CA alert on read | 100 |

The server logged 100 unknown-authority rejections in each group.
The controls isolate a timing-dependent diagnostic. They do not measure
its frequency in ordinary CI, establish TCP packet order or show the
precise timing of the original run. The original log lacks server-side
handshake traces. A generic connection failure in isolation cannot
establish a certificate rejection.
