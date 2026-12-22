# Version 1 follow cursors

The development baseline comes from commit
`d94a0c15f464efba86205929d56a4baf44e17243` with Go 1.27.5 on darwin/arm64.
The producer's `encodeCursor` packed synthetic positions for both path
styles in one run. No files or identities from the producer machine are
needed. Each platform reads its own fixture because decoding checks native
absolute paths.

Each file holds an empty cursor and one with three positions. The latter
covers an empty file, four bytes (`one\n`) and a file at offset 4294967297
ending with 253 ASCII zeroes and `123`. The expected checksums in
`compatibility_test.go` are the first eight bytes of SHA-256 over those
four and 256 bytes respectively.

To reproduce in a fresh directory from the repository root, run

```sh
producer=$(mktemp -d)
git archive d94a0c15f464efba86205929d56a4baf44e17243 | tar -x -C "$producer"
cp internal/follow/compatibility_test.go "$producer/internal/follow/"
FOLLOW_CURSOR_OUTPUT="$producer/baseline" go test -C "$producer" -count=1 ./internal/follow -run '^TestGenerateCursors$'
```

The generator refuses an existing output directory. Compare decoded
positions since DEFLATE output can vary. Ordinary tests must read saved
cursors so a matching change in writer and reader cannot conceal a break.
Replace this development baseline only after review. Keep deployed fixtures
immutable and add new ones alongside them (ADRs 0021 and 0033).
