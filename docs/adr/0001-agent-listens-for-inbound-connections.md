# 0001. The agent listens; remote systems connect in

- **Status:** accepted
- **Date:** 2026-12-06

## Context
The agent and the systems that drive it need a connection model. It decides the
protocol, how log streaming resumes, and what the network must allow.

## Decision
The agent is primarily passive. It listens for inbound connections and acts on
requests from remote systems. The only planned outbound request is a startup
notification to a configured remote service (CONN-2, CONN-3).
[M9](../plan.md#m9-startup-notification) depends on deciding which CA
verifies that service (Q43).

## Alternatives considered
- **Agent dials out and holds a connection to a controller.** Works through NAT
  and inbound firewalls, but makes the agent depend on one always-available
  controller.
- **Both directions.** More code and more states to test, with no current need.

## Consequences
- The SUT must be reachable on a listening port, so installation may need a
  firewall rule.
- Remote systems need the agent's address. The planned notification
  could carry it.
- Reconnecting after a network interruption is always started by the client, so
  log streaming must let a client resume from where it left off.
- The agent runs normally when no remote system is available.
