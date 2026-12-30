# Releases

Each successful main build publishes the qualified wheel, three agent
binaries, manifest and checksums together in
[GitHub Releases](https://github.com/bhilton/remote-agent/releases).
Pin the exact version in the controller. For tag `v0.1.0`, for example,
use `0.1.0` for both the wheel and the agent. Before deploying with
retained state, follow the [compatibility checklist](state-compatibility.md).

## Assemble a release candidate

From the root of a clean Git checkout, use the Go version in
[`go.mod`](../go.mod), uv and Python 3.14 or 3.15. The builder needs
access to the Go modules and the wheel build backend. Choose **one**
of these commands. The first rehearses a release locally. The second
accepts the version spelling used by a Git tag.

```sh
uv run --locked --project python scripts/build_release.py --version 1.2.3 --output dist/1.2.3
uv run --locked --project python scripts/build_release.py --tag v1.2.3-rc.1 --output dist/1.2.3rc1
```

Both commands build the checked-out commit. The tag argument supplies
a name only. It does not create a tag or select a revision. Use three decimal
components without leading zeros and an optional `rc` number. For
example, the second command gives the agent and wheel the same version,
`1.2.3rc1`, so the controller can compare its pin directly.

Give each build a fresh destination under the ignored `dist/` directory
or outside the checkout. Use one writer per destination. The builder
checks the staged files before renaming the directory into place.
Existing output is refused.

## Check the result

For version `1.2.3` expect these files together.

```text
dist/1.2.3/
├── remote_agent_client-1.2.3-py3-none-any.whl
├── remote-agent-linux-amd64
├── remote-agent-linux-arm64
├── remote-agent-windows-amd64.exe
├── manifest.json
└── SHA256SUMS
```

The manifest records the version, full source revision and one entry
per target. Each entry gives the inspection values `os` and `arch`, the
local filename and its SHA-256 digest. `SHA256SUMS` covers the wheel,
manifest and three programs. Keep a trusted copy of the checksums when
transferring files. A checksum file supplied alongside altered binaries
cannot authenticate them.

Assembly checks the wheel metadata and Go build information. Before
deployment, exercise the exact files on each target and check the
installed wheel version and the agent's reported version against the
intended controller pin. Preserve the qualified bytes. A rebuild can
select a different build backend or toolchain. Follow the
[state compatibility checklist](state-compatibility.md) before retaining
state across releases.

## Qualify a candidate on one host

Record the SHA-256 digest of `SHA256SUMS` on the trusted build machine
immediately after assembly. For example, on Linux run
`sha256sum dist/1.2.3/SHA256SUMS`. Retain the first field separately
with the intended version and commit. Computing this value from a
download would also accept a replacement with regenerated checksums.

On Linux x86-64, Linux ARM64 or Windows x86-64, use a clean checkout
of that commit with the build prerequisites above. Provide the six
files in one directory and replace `DIGEST` with the saved hexadecimal
value. Use the Python minor version you want to qualify.

```sh
uv run --no-project --python 3.14 scripts/qualify_release.py --candidate dist/1.2.3 --version 1.2.3 --checksums-sha256 DIGEST
```

The command checks a private copy, installs the wheel in a fresh
environment and runs the native agent over mutual TLS. It checks the
installation record against the staged wheel because a resolver override
can select a different build with the same version. The test helper
and example executor are built locally. The installed package
and every agent start must match the pin. The consumer, controller,
workload, failure and restart exercises must all run and pass. A
missing result or skipped case fails qualification. The source checkout
and supplied files stay unchanged.

A pass covers the host and interpreter used. Repeat with the same files
on each required platform before distribution. macOS can assemble
candidates but has no release executable to qualify.

## Hosted qualification

On pull requests and pushes to main, CI transfers one candidate to all
four Linux and Windows test jobs in the qualification matrix. Each job
checks the downloaded files against the producer's digest and pin, the
native target against the matrix and the Python version in the new
wheel environment. Development tests run independently.

Rerun an individual qualification job to retry with the same files.
CI retains the artifact for three days. If it has expired, rerun the
whole workflow to build and qualify a fresh candidate before publication.

## Publish from main

Choose the version increment in the squash commit subject. CI reads
the full history of the pushed commit and counts each commit since
the last reachable release tag. A failed build can leave a gap.

| Subject marker | Example starting at `v0.1.2` |
| --- | --- |
| None | `v0.1.3` |
| `(MINOR)` | `v0.2.0` |
| `(MAJOR)` | `v1.0.0` |

The root Go module supports v0 and v1 tags. A v2 release requires
a module path change. Pull requests use temporary versions and never
publish.

After `check` passes on main, the publisher verifies the original
candidate against the producer's digest, version and commit. It creates
the tag at that commit and attaches the six files. Keep immutable
releases enabled so neither the tag nor the assets can be replaced.

### Interrupted publication

Inspect the tag, release and any draft before retrying. If neither
tag nor release exists, retry the publisher with the original
candidate while it is available. If the tag exists, the publisher
will refuse to reuse it. Check the tagged commit and files against
the original run before completing a draft manually. If the original
files cannot be verified, leave the version unused and publish from
a new commit. Correct a published release with a new version.
