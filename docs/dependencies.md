# Reviewing dependency updates

[Renovate](../renovate.json) opens routine PRs on Mondays, Pacific time,
with up to three open at once. Use the Dependency Dashboard issue to see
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
  even on a minor or patch PR. A module can require a new major version of another module,
  even when Renovate needs dashboard approval to propose that major
  directly. Use `go mod why -m <module>` to trace an unexpected dependency.
  Run `go mod tidy -diff` to check the result. Investigate a
  [shipped dependency check](../acceptance/dependencies_test.go) failure
  before changing the allowlist.
- **Python.** Review the weekly `examples/controller/uv.lock` refresh for
  major changes too. The declared ranges allow them. Keep changes to the
  supported Python versions deliberate. Check the locked tests and the
  controller integration jobs on Linux and Windows.
- **Actions.** Verify the full commit against the upstream release tag.
  Keep the version comment beside the pin. The runner images define
  platform coverage and change separately.

## Maintaining the integration

Give the hosted Renovate app access to this repository only. Enable the
GitHub dependency graph and Dependabot alerts, and check that the app can
read alerts and update workflows. Leave Dependabot security PRs off to
avoid duplicate fixes. Renovate can propose security fixes outside the
weekly window and routine PR limit. Review alerts even if no PR appears.

After changing the policy, run `renovate-config-validator --strict` from
the repository root. Check the dashboard for both workflows, `go.mod` and
`examples/controller/pyproject.toml`. The recommended preset normally
ignores examples, so the configuration excludes that preset rule.
