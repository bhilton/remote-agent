# Version 1 follow cursors

Each immediate directory holds one generation. Both files record the
same producer revision, version and operating system/architecture because
one run generates both path styles. Tests check the pair and decode the
native file because the reader validates absolute paths. Each file holds
an empty cursor, a cursor for several files and the expected positions
for the latter. Keeping those expectations with each generation lets
new test inputs change without changing what an older cursor means.

The development baseline predates automatic provenance recording. Its
original tokens came from development version `0.0.0-dev`, commit
`d94a0c15f464efba86205929d56a4baf44e17243` with Go 1.27.5 on darwin/arm64.
The metadata and expected positions were added separately. The synthetic
positions cover an empty file, four bytes (`one\n`) and a file at offset
4294967297 ending with 253 ASCII zeroes and `123`. The checksums are the
first eight bytes of SHA-256 over those four and 256 bytes respectively.

## Check saved cursors

From the repository root, run the reader without generating new tokens.
Check the verbose output for the expected generations. Run on both Unix
and Windows to exercise both path styles.

```sh
go test -count=1 -v ./internal/follow -run '^TestReadHistoricalCursors$'
```

## Generate a candidate

Follow the [deployment checklist](../../../../docs/state-compatibility.md).
From the root of a clean checkout of the candidate, set `version` to
the selected release version and write to a fresh directory outside
the checkout.

```sh
output=$(mktemp -d)
FOLLOW_CURSOR_OUTPUT="$output/${version:?}" go test -count=1 -buildvcs=true \
  -ldflags="-X github.com/bhilton/remote-agent/internal/buildinfo.Version=$version" \
  ./internal/follow -run '^TestGenerateCursors$'
```

The generator requires a clean VCS stamp and refuses an existing
directory. Review both files against the candidate and its inputs before
copying the release directory here in a separate checkout of the same
revision. Repeat the [reader check](#check-saved-cursors) with the new
generation present. Compare decoded positions because
DEFLATE output can vary. Ordinary tests read the saved tokens so matching
writer and reader changes cannot conceal a break. Replace the development
baseline only after review. Keep deployed generations immutable and add
new ones alongside them (ADRs 0021 and 0033).
