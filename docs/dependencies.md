# Reviewing dependency updates

[Renovate](../renovate.json) opens routine PRs on Mondays, Pacific time,
with up to three open at once. The hourly limit matches the open PR limit
so one scheduled run can fill all three slots. Use the dashboard to see
deferred updates and request a PR for a major upgrade or a new Go minor
release. Dashboard approval creates a proposal. Every merge still needs
owner approval.

## What to review

- **Go.** CI installs the exact patch in `go.mod`. Review new Go lines
  separately from patches because the directive also sets the minimum
  version for consumers. Renovate filters known requirements for
  newer Go lines, but a module may still need a newer patch. Review
  any change to the `go` directive. For a major module upgrade, handle
  import path changes and run `go mod tidy` manually.
  Check the changelog of each version-zero module, including those
  in the indirect group ([ADR 0024](adr/0024-dependencies-and-cgo.md)).
  For `kin-openapi`, check that the [negative cases](../acceptance/openapi_check_test.go)
  still reject invalid responses.
- **Indirect Go modules.** Renovate updates explicit `// indirect` entries
  and runs `go mod tidy` for routine updates. Review the resolved diff
  even on a minor or patch PR. A module can require a new major version
  of another module even when a direct proposal needs dashboard approval.
  Use `go mod why -m <module>` to trace an unexpected dependency.
  Run `go mod tidy -diff` to check the result. Investigate a
  [shipped dependency check](../acceptance/dependencies_test.go) failure
  before changing the allowlist.
- **Python.** The client and examples share the workspace `uv.lock` at the
  repository root. Review its weekly refresh for major changes too. The
  declared ranges allow them. Keep changes to supported Python versions
  deliberate. Verify all projects with `uv lock --check` at the root
  and check the installed wheel and controller integration on Linux and
  Windows. The wheel declares runtime ranges independently of this lock.
- **Actions.** Verify the full commit against the upstream release tag.
  Keep the version comment beside the pin. The runner images define
  platform coverage and change separately.

## Checking Go vulnerabilities

The [govulncheck workflow](../.github/workflows/govulncheck.yml) scans the
agent and client on pull requests and pushes to `main`. It runs again
daily at 14:37 UTC so a new advisory can surface between commits. Daily
and manual runs also check the Go tests. Use **Actions → govulncheck →
Run workflow** for a full check. Each target has its own result.

To reproduce a result, use the Go release in `go.mod` and run the
workflow's pinned `go install` command on the host. Put the Go binary
directory on your PATH. Then run these commands from the repository
root in a POSIX shell, substituting the affected target. This example
stops at the first failure. Hosted full scans report each step separately.

```sh
(
  set -e
  export GOTOOLCHAIN=local CGO_ENABLED=0 GOOS=windows GOARCH=amd64
  govulncheck ./cmd/remote-agent ./client ./internal/agent ./internal/runner
  govulncheck -test ./...
  tmp=$(mktemp -d)
  go test -c -o "$tmp/acceptance.test" ./acceptance
  govulncheck -mode=binary "$tmp/acceptance.test"
)
```

The first scan names the entry points reached through command dispatch.
The last scan checks linked symbols in the acceptance test because the
source scan can miss dependencies imported only by tests
([ADR 0024](adr/0024-dependencies-and-cgo.md)).

For a finding, check the advisory, target and call path. Binary results
identify symbols without a call path. Check whether the affected code
ships or is used only in tests. Update the affected module or the Go
patch in `go.mod` for a standard library fix, then rerun the scan.
If no fix exists, document the exposure and agree on a mitigation.
For a scanner or database error, restore access or fix the build and
rerun the check. A failed scan leaves coverage unknown.

## Setting up Renovate

The [workflow](../.github/workflows/renovate.yml) runs daily and on manual
dispatch from the default branch. It checks one repository and requires
its Renovate configuration. Daily runs let security fixes bypass the Monday
window and routine PR limit. Keep the dependency graph and Dependabot
alerts enabled. Leave Dependabot security PRs off to avoid duplicates.

1. In repository settings, create an environment named `renovate`. Under
   deployment branches and tags, allow only the default branch. A required
   reviewer would pause every scheduled run.
2. Create a [fine-grained personal access token](https://github.com/settings/personal-access-tokens/new)
   for the repository owner. Select only this repository, choose an expiry
   and grant the [Renovate permissions](https://docs.renovatebot.com/modules/platform/github/#running-using-a-fine-grained-token).
   Give **Commit statuses**, **Contents**, **Issues**, **Pull requests** and
   **Workflows** read and write access. Give **Dependabot alerts** read
   access. For an organization owner, also grant **Members** read access
   and check whether approval is required.
3. In that environment, add the token as the secret `RENOVATE_TOKEN`.
   Keep it out of repository-wide secrets so other branches cannot use
   the credential. Use a dedicated automation account where available.
4. Once the workflow is on the default branch, choose **Actions → Renovate
   → Run workflow** on that branch. Manual runs still respect the schedule.
   Check the Dependency Dashboard for the workflows, the
   `golang.org/x/vuln` scanner pin, `go.mod`, `python/pyproject.toml`,
   `examples/controller/pyproject.toml` and `examples/workload/pyproject.toml`.
   Check for workspace lock maintenance and confirm CI starts on an update PR.

Before expiry, replace the environment secret, run the workflow and revoke
the old token after verifying success. After a transfer, confirm the
destination allows the action, container image and token. Check the
environment restriction and issue a token for the new owner.

After changing the policy, run `renovate-config-validator --strict` from
the repository root. The recommended preset normally ignores examples,
so the configuration excludes that preset rule.
