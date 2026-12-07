# 0007. Every authenticated client has full access

- **Status:** accepted
- **Date:** 2026-12-06

## Context
Normally one remote system uses an agent at a time, but nothing prevents
several from connecting.

## Decision
The agent accepts several clients at once. Every authenticated client can see
and interrupt every process. There are no per-client ownership rules or roles.

## Alternatives considered
- **Per-client ownership of processes.** More state and more rules for a case
  that rarely occurs in practice.

## Consequences
- Authentication is the only access boundary.
- Process identifiers are global to the agent, not scoped to a connection.
- A second client, such as a developer following logs, needs no special
  support.
