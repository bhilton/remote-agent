# 0002. Secure by default, with an explicit developer mode

- **Status:** accepted
- **Date:** 2026-12-06

## Context
The agent runs arbitrary commands, usually with full privileges. An open
listener is a remote administrator shell. Developers also need to run it
locally without setting up credentials.

## Decision
- Authentication and encryption are required by default.
- A developer mode turns both off for local testing and is easy to enable.
- In developer mode the agent listens only on the loopback address unless a
  second explicit setting says otherwise.
- Provisioning places the production credential files on the SUT.

The mechanism is mutual TLS ([ADR 0008](0008-mutual-tls.md)). The loopback
address keeps other machines out, not a web page in a browser on the same
machine; [ADR 0034](0034-requests-from-a-browser.md) covers that.

## Alternatives considered
- **Assume an isolated network and make security opt-in.** Simpler, but unsafe
  as a default for software that others will deploy.
- **An enrollment protocol for credentials.** Not needed while provisioning
  can place a file.

## Consequences
- The acceptance suite must cover both modes.
- Developer mode must be obvious when it is active, for example in the agent's
  own logs and in the planned
  [startup notification](../plan.md#m9-startup-notification).
- An insecure agent cannot be exposed to the network by one mistaken setting.
