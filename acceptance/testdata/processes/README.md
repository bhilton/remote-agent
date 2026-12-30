# Retained process records

The development baseline uses format 2 from revision
`84bef381a414ff5fdb4d2b1afece4377ad73dd90` on darwin/arm64. Each set's
manifest identifies the producer and records the original requests and
what its API returned. Keep the stored bytes intact, including empty
capture files. Git text conversion is disabled inside each set.

## Check saved records

From the repository root, run the reader against private copies of every
set. Check the verbose output for the expected generations.

```sh
go test -count=1 -v ./acceptance -run '^TestProcessCompatibility$'
```

Ordinary CI runs the same test.
It checks recovery and request ID reuse across versions. In scratch state
it also removes a stopping event and damages a journal to check stop
recovery and ID reservation. It never runs the generator. A passing test
covers the current reader with an earlier writer. Rollout also requires
checking the reverse direction with the actual versions (ADR 0013).

## Generate a candidate

Follow the [deployment checklist](../../../docs/state-compatibility.md).
Keep the producer revision fixed while reviewing the new fixtures in a
separate checkout. A newer reader could hide a failure in the candidate.

Use a trusted native agent built from a clean Git checkout with VCS
metadata. The command executes that binary in developer mode. On Unix
the producer needs bash on PATH. From the repository root, supply an
absolute binary path and a fresh directory under an existing parent.

```sh
go test ./acceptance -count=1 -run '^TestGenerateProcessFixtures$' -args \
  -fixture-agent=/absolute/path/to/remote-agent \
  -fixture-dir=/absolute/path/to/new-set
```

Generation refuses existing destinations. A failed run may leave a partial
set. Choose a fresh destination for the next attempt. The harness runs
synthetic commands with simulated boot identities. To model interruption
it removes the final event from one completed command in temporary state
after shutdown, then restarts the producer under another boot identity
so the producer writes the reboot verdict. No host reboot is needed.

Review the provenance, requests, outcomes, scripts and raw records before
copying a complete candidate here under a new name. Check for host paths,
real machine identities and secrets. Process IDs and times vary by run.
Repeat the [reader check](#check-saved-records) with the new set present.
Replace the development baseline only through a
reviewed change before first deployment. Keep every deployed set immutable
and add sets for subsequent versions (ADR 0021).
