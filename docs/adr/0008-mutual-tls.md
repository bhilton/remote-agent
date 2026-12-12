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
An agent accepts only certificates from the client CA. The agent presents its
own certificate when it sends the startup notification.

## Alternatives considered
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
  as a different agent to a client. A client that needs to rule this out pins
  the certificate fingerprint that the agent reports in its startup
  notification.
- Developer mode skips all of this (ADR 0002).
