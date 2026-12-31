# 0011. The implementation language is Go

- **Status:** accepted
- **Date:** 2026-12-06

## Context
The candidates were Go and Rust. There are no hard targets for idle memory,
CPU or binary size (PERF-1). The baseline platforms are Windows 10 on x86-64
and Ubuntu 24.04 on x86-64 and ARM64, with macOS desirable (PLAT-1, PLAT-2).

## Decision
Build the agent and its runner role as one static Go binary without cgo.
Apply the same policy to the
[planned Windows launcher](0006-windows-session-launcher-is-optional-component.md).

## Alternatives considered
- **Rust.** Smaller idle footprint, which matters most for the per-process
  runner. Without a footprint constraint this does not outweigh slower
  iteration and harder cross-compilation.

## Consequences
- One toolchain cross-compiles every target from any development machine.
- TLS, HTTP and JSON come from the standard library, which keeps third-party
  dependencies few.
- Each running command adds a runner process. The [hosted measurements](../experiments/2026-12-perf.md)
  give a baseline for that memory cost. PERF-1 targets still require
  [representative machines](0044-performance-measurements.md).
- Supported operating system versions follow what the Go toolchain supports.
