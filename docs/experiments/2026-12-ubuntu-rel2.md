# REL-2 across a forced Ubuntu ARM64 restart

On 2026-12-16 the external controller ran `TestUbuntuReboot` once on the
assigned Ubuntu 24.04 ARM64 guest under Lima in VZ plain mode. The agent,
helper and controller came from `363232484a72467fa360049d5a2ad067609a22bd`.
The case passed [ADR 0047](../adr/0047-disruptive-reboot-controller.md)
for this run.

## Evidence

The host journal recorded five authenticated requests. The initial
agent description matched the first transient unit and listen file.
One submission returned a new process in `accepted`. Lookup returned
`running`. Over SSH the controller checked the helper's unique listener
response and the unit identity. About 2 ms separated recording this probe
and recording that the forced restart command had started. An unrelated
exit in that interval cannot be excluded.

After three unavailable observations, the original SSH key authenticated
the guest on a different port. The persistent marker matched and the
kernel boot UUID changed. The host confirmed this independently about
7.7 seconds after recording intent. The host then started one recovery
unit with the original configuration and state. The authenticated agent
description matched the fresh listener and reported a changed boot ID.

The final lookup requested no output. Both process and request IDs
matched. The process was `finished` with outcome `interrupted`, reason
`reboot`, a completion time, an explanation and no exit code. The host
verified the recovery unit, stopped it and removed credentials and the
run directory. The process and reason findings both passed.

This run covers abrupt interruption on this guest. It cannot establish
durability under every loss of power, graceful shutdown behavior,
automatic service startup or results on other targets. The measured
transient units predate cgroup delegation. The forced case requires
interruption of this gated command. An [orderly shutdown](2026-12-ubuntu-graceful.md)
can give the runner time to record an exit.

## Repeat

[Prepare the host](2026-12-ubuntu-rehearsal.md#prepare-the-host)
with an exclusively assigned disposable guest.
A forced restart can lose guest data. Prevent other management, cloning,
rollback or reassignment during the run. Replace the example instance
name with the assigned guest. Run on the host with a fresh evidence path.

```sh
go test -count=1 -v -timeout=10m -run '^TestUbuntuReboot$' ./acceptance \
    -args -force-restart-instance disposable-ubuntu \
    -reboot-bundle "$out/bundle" -reboot-evidence "$out/reboot.jsonl"
```

Keep the private journal outside the checkout. Check that the named
case ran, `simulated` is false, cleanup succeeded and the final
classification is `passed`. The default helper lifetime is ten minutes.
It must still cover the full recovery allowance (five minutes by default)
at the probe. Allow time for preparation and cleanup in Go's test timeout.

Never repeat an uncertain restart or agent launch. If the guest does
not return or assignment is uncertain, inspect host evidence first.
Reestablish assignment independently before any guest operation.
The journal identifies the directory and units that may remain.
