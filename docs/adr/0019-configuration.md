# 0019. Configuration is one JSON file named on the command line

- **Status:** accepted
- **Date:** 2026-12-07

## Context
Settings and credentials must carry over across updates and live apart from
binaries and state (ADR 0010). One persistent volume can serve several
operating systems and a recovery environment. Each mounts the volume at a
different path and keeps state somewhere else. The agent is started by whatever
the host provides (OPS-1, REL-3). Security is on by default, with a developer
mode for local use (ADR 0002).

## Decision
**Command line.** Use `--config` to select the file at startup.
There is no search path or default location. Only `--dev` can enable
developer mode. All other settings come from the file, so the launcher's
environment cannot silently change them. See the [configuration reference](../configuration.md)
for invocation, exit codes, settings and defaults.

**File.** One JSON object in UTF-8. A relative path in it is resolved against
the directory that holds the file. That directory is the configuration
location of ADR 0010. Credentials can sit beside the file. A deployment that
boots more than one environment from the same volume gives each environment
its own file.

**Credentials.** The [TLS settings](../configuration.md#mutual-tls) name
the certificate chain, matching private key and trusted client CAs.
Both peers require a nonempty bundle of complete CA certificates.
Accepting a valid subset would hide a partial replacement. Multiple
client CAs allow provisioning to trust both issuers during rotation.

The binaries location is the directory of the running executable. It is not a
setting. Whether self-update needs more than that is part of Q34.

**Rules.**
- Read configuration once at startup. Load credentials again on
  [each new handshake](0041-replaced-certificates-apply-to-new-connections.md)
  so new connections see replacements. Existing connections retain
  their authenticated sessions (SEC-6).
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
- **TOML or YAML.** Both allow comments, but each needs another parser.
  The standard JSON decoder already meets the format requirements
  ([dependency policy](0024-dependencies-and-cgo.md)).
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
  [file](../configuration.md#the-file).
- A mistyped setting name is not fatal. This is safe because security
  settings fail closed: a mistyped TLS setting leaves mutual TLS incomplete,
  and the agent refuses to start.
- Developer mode cannot be enabled by editing a file, and it is visible in
  the agent's command line.
- `remote-agent serve --dev` runs with no setup (SEC-2).
- The [acceptance harness](0022-acceptance-harness.md) can isolate each
  test agent with a private configuration file.
