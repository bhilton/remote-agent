# Reviewing dependency updates

The [Renovate workflow](../.github/workflows/renovate.yml) runs daily.
The [repository policy](../renovate.json) schedules routine PRs for
Mondays, Pacific time, with limits of three per hour and three open at
once. Security fixes can bypass the routine window and limits.
Approving a proposal on the Dependency Dashboard lets Renovate open a PR.
Every merge still needs owner approval.

| Dependency | How routine changes reach review |
| --- | --- |
| Direct Go modules | Renovate proposes minor and patch updates. |
| Explicit indirect Go modules | Renovate groups minor and patch updates and runs `go mod tidy`. |
| Go toolchain | Patches are automatic proposals. Approve a new minor release on the dashboard. |
| Python workspace | Weekly lock maintenance refreshes versions within the declared ranges. |
| GitHub Actions | Renovate groups digest, minor and patch updates. |
| Major version proposals | Approve on the dashboard. Transitive major changes can still enter through another update. |
| Runner images and `requires-python` | Maintainers change these manually because they define platform coverage. |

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
- **Indirect Go modules.** Review the resolved diff even on a minor or
  patch PR. A module can require a new major version of another module.
  Use `go mod why -m <module>` to trace an unexpected dependency.
  Run `go mod tidy -diff` to check the result. Investigate a
  [shipped dependency check](../acceptance/dependencies_test.go) failure
  before changing the allowlist.
- **Python.** Review the shared `uv.lock` for major changes too. At the
  repository root, run `uv lock --check` to verify consistency with all
  three projects. Run `make integration` on Linux or macOS or use the
  [PowerShell instructions](../python/README.md#run-checks) on Windows.
  The [integration test](../acceptance/python_client_test.go) installs
  the wheel with runtime constraints exported from the lock. Consumers
  can resolve other versions within the wheel's declared ranges.
  Check the Linux and Windows CI results before merging.
- **Actions.** Verify the full commit against the upstream release tag.
  Keep the version comment beside the pin. The runner images define
  platform coverage and change separately.

## Checking Go vulnerabilities

On pull requests and pushes to `main`, the [CI gate](../.github/workflows/ci.yml)
requires the [govulncheck workflow](../.github/workflows/govulncheck.yml)
to scan the agent and client across all four build targets. The daily
run at 14:37 UTC can surface new advisories between commits. Daily and
manual runs add a source scan including tests and a binary scan of the
acceptance suite. Use **Actions → govulncheck → Run workflow** for a full
check. Each target has its own result.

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

The workflow checks one repository from the default branch and requires
its Renovate configuration. Keep the dependency graph and Dependabot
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
   → Run workflow** on that branch. [Verify the run](#verify-a-renovate-run)
   even if no PR opens.

Before expiry, replace the environment secret, run the workflow and revoke
the old token after verifying success. After a transfer, confirm the
destination allows the action, container image and token. Check the
environment restriction and issue a token for the new owner.

### Validate a policy change

From the repository root, run `renovate-config-validator --strict` with
the Renovate version in the [workflow](../.github/workflows/renovate.yml).
The recommended preset normally ignores examples, so the configuration
excludes that preset rule.

To use npm without adding a project dependency, set `version` to the
numeric tag between `renovate:` and `@sha256:` in `renovate-image`.
Use a Node.js version supported by that package and npm with
`--allow-scripts` support. In a POSIX shell, run

```sh
npm exec --allow-scripts=re2 --package="renovate@${version:?}" -- renovate-config-validator --strict
```

Check that the validator reads `renovate.json` and reports success.
If it warns that RE2 is unavailable, resolve the native module installation
before relying on regex validation. This check needs no Renovate token.

## Verify a Renovate run

1. Confirm the `update` job ran on the default branch. Check its logs
   for dependency extraction or lookup errors.
2. Check the Dependency Dashboard for Actions, `go.mod`, the client and
   both examples' `pyproject.toml` files, workspace lock maintenance and
   the `golang.org/x/vuln` scanner. Renovate looks for
   `go install golang.org/x/vuln/cmd/govulncheck@v` followed directly by
   three dot-separated numbers in the workflow. Moving the version into
   a variable can silently break discovery. Recheck the dashboard after
   editing that line.
3. Look for deferred updates, pending approvals and open PRs occupying
   the available slots. Manual runs still respect the routine schedule.
   A successful run outside the Monday window can leave updates pending.
4. When a PR opens, confirm CI starts. A run with no proposals cannot
   verify PR creation or the resulting checks.
