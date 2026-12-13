# 0019. Configuration is one JSON file named on the command line

- **Status:** accepted
- **Date:** 2026-12-07

## Context
Settings and credentials must carry over across updates and live apart from
binaries and state (ADR 0010). One persistent volume can serve several
operating systems and a recovery environment. Each mounts the volume at a
different path and keeps state somewhere else. The agent is started by whatever
the host provides (OPS-1, REL-3). Security is on by default, with a developer
mode for local use (ADR 0002). Third-party dependencies are kept few
(ADR 0011).

## Decision
**Command line.** The agent role is started as `remote-agent serve`, with two
options:
- `--config <path>` names the configuration file. There is no search path and
  no default location.
- `--dev` turns on developer mode. Nothing else can turn it on.

Every other setting is in the file. Environment variables are not read.

The exit code is 0 when the agent stops because it was asked to, and when it
only prints help. It is 1 when the agent cannot start or stops with an error,
and 2 when the command line is wrong.

**File.** One JSON object in UTF-8. A relative path in it is resolved against
the directory that holds the file. That directory is the configuration
location of ADR 0010, and credentials sit beside the file. A deployment that
boots more than one environment from the same volume gives each environment
its own file.

Settings in the first milestone:

| Setting | Meaning | Default |
|---|---|---|
| `listen` | Address and port to serve on | Port 8443, on all interfaces. In developer mode, on the loopback address. |
| `state_dir` | The state location (ADR 0010) | None; it is required. In developer mode, `remote-agent-dev` under the operating system's temporary directory. |
| `log` | The agent's own log ([ADR 0020](0020-agent-log.md)) | See that record |
| `developer` | Settings that exist only in developer mode | None |

Mutual TLS uses three required paths in the `tls` object. `certificate`
names the agent certificate followed by any intermediates, `private_key`
names the matching key and `client_ca` names the CAs trusted to issue
client certificates. All three files use PEM. Both peers require a nonempty
bundle of complete CA certificates. Accepting a valid subset would hide
a partial replacement. Multiple client CAs allow
provisioning to trust both issuers during a rotation.

The binaries location is the directory of the running executable. It is not a
setting. Whether self-update needs more than that is part of Q34.

**Rules.**
- The file is read once, at start. Certificate files are the exception: they
  are reloaded when replaced (SEC-6).
- An invalid value stops the agent from starting, with a message on stderr.
  The value `null` is invalid for every setting.
- An unknown setting is logged as a warning and otherwise ignored. Names are
  matched exactly, including upper and lower case.
- A UTF-8 byte order mark at the start of the file is accepted, because
  common Windows tools write one.
- `listen` has the form `address:port`. The address is an IP address, or
  empty for every interface: `127.0.0.1:8443`, `[::1]:8443`, `:8443`. A host
  name, `localhost` included, is an invalid value, so that the loopback rule
  of developer mode never depends on a resolver. Port 0 lets the operating
  system choose the port ([ADR 0022](0022-acceptance-harness.md)).
- Without `--dev`, the agent refuses to start unless mutual TLS is completely
  configured. A missing or unreadable credential is an error. It never falls
  back to serving without authentication.
- With `--dev`, authentication and encryption are off, TLS settings are
  ignored with a warning, and `--config` is optional. A `listen` address that
  is not a loopback address is refused unless `developer.allow_non_loopback`
  is true.
- A `developer` object in the file without `--dev` stops the agent from
  starting.

## Alternatives considered
- Fixed credential filenames would tie provisioning to one directory layout
  and naming convention.
- **TOML or YAML.** Both allow comments, but each needs a third-party parser.
- **Environment variables.** Every process the agent starts would inherit
  them, and the different startup mechanisms set them in different ways.
- **A search path or a conventional operating system location.** Lost at a
  reimage (ADR 0010), and ambiguous when one volume holds several
  environments.
- **Developer mode as a setting in the file.** A provisioned file could then
  turn security off.
- **Rejecting unknown settings.** Catches typing mistakes, but a file written
  for a newer version would stop an older version from starting, which breaks
  the fallback after a failed update (ADR 0013).
- **A command-line option per setting.** A second place to look for every
  setting.

## Consequences
- The command line `remote-agent serve --config <path>` is a contract with
  whatever starts the agent.
- JSON has no comments, so the documentation carries an explained example
  file: [configuration.md](../configuration.md).
- A mistyped setting name is not fatal. This is safe because security
  settings fail closed: a mistyped TLS setting leaves mutual TLS incomplete,
  and the agent refuses to start.
- Developer mode cannot be enabled by editing a file, and it is visible in
  the agent's command line.
- `remote-agent serve --dev` runs with no setup (SEC-2).
- The acceptance suite writes one configuration file for each agent it starts
  ([ADR 0022](0022-acceptance-harness.md)).
