# Portable acceptance suite

Build on a machine with Git and the repository's Go version. From a
clean repository root, choose a new archive path outside the checkout
on a filesystem supporting hard links. For example, on a Mac or Linux host
run the following to prepare an Ubuntu ARM64 bundle.

```sh
go run ./acceptance/bundle -target linux/arm64 -o /tmp/acceptance-linux-arm64.tar.gz
```

Targets are `linux/amd64`, `linux/arm64`, `windows/amd64` and, for
development, `darwin/arm64`. Commit local changes first. The builder
checks imports and dependencies, builds without cgo and checks the
checkout again before publishing. It refuses to replace an existing file.

## Run on the target

Extract into a fresh directory, preserving executable permissions.
Alternatively deliver the extracted tree. The target needs its ordinary
system tools (including Bash on Unix), writable temporary storage and
permission to start processes and listen on local ports. It needs
neither a Go installation nor a checkout.

```sh
mkdir suite
tar -xzf acceptance-linux-arm64.tar.gz -C suite
./suite/acceptance.test -test.v -test.timeout=10m
```

On Windows, run the extracted executable from PowerShell.

```powershell
.\suite\acceptance.test.exe -test.v -test.timeout=10m
```

Capture stdout, stderr and the process exit status. The suite prints
the revision and checks the files beside the executable before running
cases. A nonzero status indicates a setup or test failure. With
`-test.run`, check that the expected cases ran because Go accepts an
empty selection. For example, use `-test.run '^TestAgentDescribesItself$'`
for a developer-mode and TLS check. The suite timeout bounds the run.
It does not extend individual agent and helper waits.

Use `-test.short` to skip listeners on all interfaces. Leave
`REMOTE_AGENT_FULL_DISK` unset unless a disposable, already full test
volume is available. Platform-specific skips still apply. Python and
performance exercises run separately. Cases that interrupt the guest
itself require an external observer ([ADR 0022](../../docs/adr/0022-acceptance-harness.md)).
