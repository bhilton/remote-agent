# Try a published release

Run the agent and controller together on a disposable Ubuntu 24.04
(x86-64 or ARM64) or Windows x64 machine. Verify mutual TLS and
command output, then recover a submission after losing the reply.
A successful run prints **Installation verified**.

This trial uses loopback, temporary credentials and your current account.
For a separate controller and target, follow the [deployment guide](operations.md).
The shipped Linux service runs as root by default. For hosted checks,
skip to [Verify a release in Actions](#verify-a-release-in-actions).

Use uv, an authenticated GitHub CLI with `gh release verify-asset`, and
access to Python and wheel downloads. No checkout, Go toolchain or
workspace lockfile is needed. Choose one stable [release](release.md)
for both components. For example, tag `v0.1.39` supplies version `0.1.39`.
Substitute your chosen version throughout. Stop on any failure.

## Get the files

Use one shell and a fresh private directory on an executable volume.

**Ubuntu** — use Bash as an ordinary user with sudo, systemd and cgroup v2.

```bash
umask 077
work=$(mktemp -d /var/tmp/remote-agent.XXXXXXXX) && cd "$work"
case "$(uname -m)" in
  x86_64) binary=remote-agent-linux-amd64 ;;
  aarch64) binary=remote-agent-linux-arm64 ;;
  *) echo "Unsupported architecture"; exit 1 ;;
esac
version=0.1.39
repo=bhilton/remote-agent
wheel="remote_agent_client-$version-py3-none-any.whl"
gh release download "v$version" -R "$repo" -p "$binary" -p "$wheel"
gh release verify-asset "v$version" "$binary" -R "$repo"
gh release verify-asset "v$version" "$wheel" -R "$repo"
install -m 700 "$binary" remote-agent
uv venv --python 3.14 .venv
python=.venv/bin/python
uv pip install --python "$python" "./$wheel"
```

**Windows** — use PowerShell 7.4 or later. Use a private temporary
directory so keys and state inherit restricted access.

```powershell
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$work = uv run --no-project --python 3.14 python -c 'import tempfile; print(tempfile.mkdtemp())'
Set-Location -LiteralPath $work
$version = '0.1.39'
$repo = 'bhilton/remote-agent'
$binary = 'remote-agent-windows-amd64.exe'
$wheel = "remote_agent_client-$version-py3-none-any.whl"
gh release download "v$version" -R $repo -p $binary -p $wheel
gh release verify-asset "v$version" $binary -R $repo
gh release verify-asset "v$version" $wheel -R $repo
uv venv --python 3.14 .venv
$python = '.venv\Scripts\python.exe'
uv pip install --python $python "./$wheel"
```

You can also download and verify on a trusted workstation. Compare the
SHA-256 digests after transfer with the verified originals before installing.

## Configure mutual TLS

Open this guide at a trusted commit or tag and save the matching
[generate_credentials.py](../examples/installation/generate_credentials.py)
and [verify_installation.py](../examples/installation/verify_installation.py)
in the working directory using **Download raw file**. Review these
source files separately. Release verification covers the two assets only.

Generate two independent sets. The verifier uses `foreign` to check
that each side rejects an unrelated issuer.

```bash
# Ubuntu
"$python" generate_credentials.py credentials
"$python" generate_credentials.py foreign
```

```powershell
# Windows
& $python generate_credentials.py credentials
& $python generate_credentials.py foreign
```

The generator refuses an existing destination. Each set uses separate
issuers for the agent and client. Their signing keys are discarded.
The credentials expire after 24 hours. Keep the files private. Commands
running as this account can read both unencrypted keys, so run only
trusted commands.

| Directory | Identity | Trusts |
| --- | --- | --- |
| `credentials/agent` | `agent.crt`, `agent.key` | `client-ca.crt` |
| `credentials/controller` | `client.crt`, `client.key` | `agent-ca.crt` |

For deployment, provision each side separately. Every trusted client
has full access. The client checks the issuing CA without matching the
hostname. Confirm the assigned machine independently and keep that
assignment stable. See [mutual TLS](configuration.md#mutual-tls).

Save this as `agent.json` in the working directory. Paths resolve relative
to that file. Port zero asks the OS for an available loopback port.

```json
{
  "listen": "127.0.0.1:0",
  "state_dir": "state",
  "tls": {
    "certificate": "credentials/agent/agent.crt",
    "private_key": "credentials/agent/agent.key",
    "client_ca": "credentials/agent/client-ca.crt"
  }
}
```

## Start the agent and verify the installation

### Ubuntu

Use sudo to create the transient unit. The agent and commands run
as your user. Delegation lets the agent manage command trees. The
weaker [process group mode](configuration.md#command-containment)
won't pass this check.

```bash
unit="$(basename "$PWD").service"
sudo systemd-run --collect --unit="$unit" --uid="$(id -u)" \
  --property=Type=exec --property=Restart=no \
  --property=Delegate=yes --property=KillMode=process \
  -- "$PWD/remote-agent" serve --config "$PWD/agent.json"
pid=$(systemctl show "$unit" -p MainPID --value)
"$python" verify_installation.py --version "$version" --pid "$pid"
```

Inspect `sudo journalctl -u "$unit"` and `state/agent/` for startup errors.
After verification, check `systemd-cgls --unit="$unit"` for the agent
alone, then run `sudo systemctl stop "$unit"`. Expect
`systemctl is-active "$unit"` to report `inactive` with a nonzero status.

### Windows

Launch directly under the current account. The verifier compares the
agent's reported identity with the launching account and requires job
object containment.

```powershell
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = [Security.Principal.WindowsPrincipal]::new($identity)
$admin = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
$agent = Start-Process -FilePath ".\$binary" -ArgumentList 'serve --config agent.json' -PassThru
try {
    & $python verify_installation.py --version $version --pid $agent.Id --user $identity.Name --elevated $admin.ToString()
} finally {
    if (!$agent.HasExited) { $agent.Kill() }
    $agent.WaitForExit()
}
```

## Interpret the result

Look for **Installation verified**. The verifier matches the listener PID
and authenticated start time, checks the installed and serving versions,
platform, account, mode, instance and readiness. Both untrusted TLS
connections must fail and a fresh connection with valid credentials
must succeed.

1. The first command exits zero with `ready` on stdout and `diagnostic`
   on stderr. Both roles share a machine, so the agent can run the
   controller's Python executable by its absolute path.
2. The second command appends a line to a new file, sleeps four seconds
   and prints `recovered`. A one-second client read timeout is intentional.
   Before replay the verifier checks for one line and records the listed
   process ID. Repeating the original request must return that same ID
   with the expected result and still only one line.

Linux requires confirmed cgroup cleanup. Windows has no per-command
cleanup field. On either OS, runners can survive the agent. Check for
remaining processes from this directory before deleting it. If a check
failed, keep state until work has settled or discard the disposable host.

In a [controller](../python/README.md), save the original request before
sending it. If you know the process ID, look it up directly. To recover
an ambiguous submission, keep the original request and instance ID
unchanged. A refusal cannot rule out earlier execution. After removal or
expiry the record can no longer prevent a second execution.

## Verify a release in Actions

Run [Verify installation](../.github/workflows/verify-installation.yml)
from `main` with an explicit stable tag.

```bash
gh workflow run verify-installation.yml -R bhilton/remote-agent --ref main -f tag=v0.1.39
```

Check all three job summaries. The workflow tests a published binary
and wheel on Ubuntu x86-64 and Windows Server 2022 with Python 3.14,
and Ubuntu ARM64 with Python 3.15. The examples come from the selected
main commit so you can exercise an earlier release with updated checks.
Record both the tag and verifier revision when reporting a result.
Hosted Windows coverage leaves Windows 10 qualification open.
