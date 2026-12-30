# Assemble a release candidate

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
a name only. It does not create a tag or select a revision. Release CI
must check out the commit identified by the tag. Use three decimal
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
