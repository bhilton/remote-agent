# Releases

Pin the exact version in the controller. For tag `v1.2.3`, use `1.2.3`
for both the wheel and the agent. Before deploying with
retained state, follow the [compatibility checklist](state-compatibility.md).

| Stage | What it establishes |
| --- | --- |
| Check | From a clean checkout, `make check-release` tests the release and installation scripts. Tests use temporary builds and simulate GitHub writes. |
| Assemble | The [builder](../scripts/build_release.py) creates a fresh candidate with one version and source revision. |
| Qualify | The [qualification script](../scripts/qualify_release.py) exercises the exact wheel and native binary on each test host. |
| Publish | After `check` passes on a push to `main`, the [publisher](../scripts/publish_release.py) reserves the tag and attaches the qualified files to a [GitHub release](https://github.com/bhilton/remote-agent/releases). |

## Assemble a release candidate

From the root of a clean Git checkout, use the Go version in
[`go.mod`](../go.mod), uv and Python 3.14 or 3.15. The builder needs
access to the Go modules and the wheel build backend. To rehearse
assembly locally, run

```sh
uv run --locked --project python scripts/build_release.py --version 1.2.3 --output dist/1.2.3
```

Use three decimal components without leading zeros. The builder uses
the checked-out commit. For a separate release-candidate rehearsal,
replace `--version 1.2.3 --output dist/1.2.3` with
`--tag v1.2.3-rc.1 --output dist/1.2.3rc1`. The tag argument supplies
the version `1.2.3rc1` for both the agent and wheel. It does not create
a tag or select a revision.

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

On pull requests and pushes to `main`, [CI](../.github/workflows/ci.yml)
transfers one candidate to all four Linux and Windows qualification
jobs. Each job checks the files against the producer's digest and pin, the
native target against the matrix and the Python version in the new
wheel environment. Development tests run independently.

Rerun an individual qualification job to retry with the same files.
CI retains the artifact for three days. Identify it by the assembly
job's artifact ID. A retried job can have a different attempt number.
If the artifact expires before qualification finishes, a full workflow
rerun builds a fresh candidate and can recalculate the version. If
publication may have started, [inspect the release first](#interrupted-publication).

## Publish from main

Choose the version increment in the squash commit subject. CI reads
the full history of the pushed commit and counts each commit since
the last reachable release tag. A failed build can leave a gap.

| Subject marker | Example starting at `v0.1.2` |
| --- | --- |
| None | `v0.1.3` |
| `(MINOR)` | `v0.2.0` |
| `(MAJOR)` | `v1.0.0` |

Automatic publication accepts only stable v0 and v1 tags. A v2 release
requires a Go module path change. Pull requests qualify temporary
release candidates and never publish.

### Verify publication

Check **Publish qualified release** in the push run for the intended
commit. The required `check` can pass even if publication later fails.
Keep immutable releases enabled so the tag and assets cannot be replaced.

1. In **Check producer outputs**, record `VERSION`, `REVISION`,
   `ARTIFACT_ID` and `DIGEST`. The artifact ID identifies the qualified
   candidate even across job retries. `DIGEST` is the SHA-256 of the
   candidate's `SHA256SUMS` file. The artifact archive has a separate digest.
2. Confirm that `REVISION` is the pushed commit and that tag `v<VERSION>`
   points to it. Check that the release is published and immutable.
   Download its assets into an empty directory and confirm the
   [six expected filenames](#check-the-result) for that version.
3. In that directory, compare the SHA-256 of `SHA256SUMS` with `DIGEST`.
   Only if they match, check the other five files against the list.
   On Linux use `sha256sum SHA256SUMS` then `sha256sum -c SHA256SUMS`.
   On macOS use `shasum -a 256 SHA256SUMS` then `shasum -a 256 -c SHA256SUMS`.
   Confirm the manifest version and revision match the producer outputs.

### Interrupted publication

A failed write may have taken effect. Inspect the exact version's tag,
release and any draft before retrying. The publisher refuses to reuse
an existing tag. Never delete or move a reserved tag.

Use the [original producer outputs and verification steps](#verify-publication)
to check any existing tag, candidate or published files. Never substitute
rebuilt files for the original qualified candidate under a reserved tag.

| Observed state | Action |
| --- | --- |
| No tag, release or draft, original qualified artifact available | Retry the publication job with that artifact. |
| No tag, release or draft, artifact expired | Rerun the entire workflow to assemble and qualify a fresh candidate. Check the resulting version. |
| Tag only | Verify the tag and all six original files before manually creating the release at that tag. |
| Draft with matching tag | Verify the original candidate and every attached file. Complete the draft with the exact six qualified files before publishing. |
| Published and verified | No retry is needed, even if the job reported failure. |
| Conflicting or unverifiable evidence | Stop. Leave the version unused and publish a new version from a new commit. |

Correct a published release with a new version.
