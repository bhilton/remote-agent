# 0008. Mutual TLS for authentication and encryption

- **Status:** accepted
- **Date:** 2026-12-06

## Context
ADR 0002 requires authentication and encryption by default. Provisioning can
place files on each SUT. Workloads usually run with full privileges, so they
can read any secret stored on the SUT.

## Decision
Connections to the agent use mutual TLS. Provisioning places on each SUT:
- the agent's own certificate and private key, and
- the CA certificate that client certificates must chain to.

Any client whose certificate chains to that CA is authenticated and has full
access (ADR 0007).

Agent certificates and client certificates are issued by two different CAs.
An agent accepts only certificates from the client CA. The planned
[startup notification](../plan.md#m9-startup-notification) will present
the agent certificate. Which CA verifies the receiving service remains
open (Q43).

Each peer checks the validity period of the other peer’s certificate chain
at the handshake using its own clock (Q73). A test that changes the SUT
clock must have a way to restore it even if the controller cannot reconnect.

The Go helper `client.TLSConfig(certificate, privateKey, agentCA string)
(*tls.Config, error)` loads the client certificate chain, matching key and
agent CA certificates from PEM files. It verifies the agent chain against
those CAs without checking the host name. Callers install the result on
their own transport and keep control of timeouts and connection reuse.

### Keeping the same target across requests (Q79)

Provisioning and orchestration establish which target owns an assignment.
The controller must keep requests on that target, including retries and
resumes across invocations. It can rely on an exclusive address assignment
for the entire operation. Where addresses can be reassigned, it needs a
trusted binding such as a target-specific certificate fingerprint from
provisioning, checked on each new connection before sending work. Account
for authorized renewal (ADR 0041) and discard pooled connections when the
assignment changes. Stop recovery if continuity is uncertain.

The serving instance check ([ADR 0053](0053-serving-instance-identity.md))
prevents a replacement from launching a command addressed to its predecessor.
It cannot detect inspection of the wrong target. A replacement trusted by
the same CA could accept an upload or supply unrelated logs or download
bytes. Recovery depends on retained process records and stable sources.

## Alternatives considered
- Probing an agent-generated installation ID adds a request and leaves a
  race before the next operation. Cloning can copy the ID. A boot ID can
  change while the same machine and evidence remain (ADR 0023).
- Checking a provisioned assignment ID on every request would reject work
  on a different assignment, but requires every operation to carry and
  enforce a second binding when routing or TLS can already enforce it.
- Ignoring expiry on the SUT would allow an expired client credential to
  retain full access while its CA remains trusted. A fixed tolerance cannot
  accommodate arbitrary clock changes.
- Leaving verification to each caller would duplicate the chain checks.
  A separate TLS option on the client would have to decide how to combine
  its settings with a caller's HTTP transport.
- **A shared token over TLS.** Simpler to provision, but a workload that reads
  the token from one SUT could then control every agent that shares it.

## Consequences
- A key stolen from one SUT cannot be used to control other agents, because
  it does not come from the client CA.
- Certificates are renewed by replacing the files. The agent loads the new
  ones without a restart. A replaced file applies to connections opened
  from then on; a client is cut off by replacing the client CA and
  restarting the agent
  ([ADR 0041](0041-replaced-certificates-apply-to-new-connections.md)).
- SUT names and addresses change when machines are reimaged, so clients check
  that the agent's certificate chains to the agent CA and do not check the
  host name.
- Without a host name check, a key stolen from one SUT could be used to pose
  as a different agent to a client. A fingerprint from a startup notification
  is useful only if the recipient can independently associate the sender
  with the expected assignment.
- Developer mode skips all of this (ADR 0002).
