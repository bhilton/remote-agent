set -euo pipefail
baseline=c1041b7df1d325ebe6d0276747f19b1638481ad6
for revision in "$baseline" HEAD; do
    root=$(mktemp -d)
    git archive "$revision" go.mod go.sum internal | tar -x -C "$root"
    for file in "$root"/internal/follow/*.go; do
        case "$file" in *_test.go) continue;; esac
        sed -e 's/files\.Open(/observed(\&counts.opens, files.Open)(/g' \
            -e 's/files\.IdentityAt(/observed(\&counts.ids, files.IdentityAt)(/g' \
            -e 's/os\.ReadDir(/observed(\&counts.dirs, os.ReadDir)(/g' \
            -e 's/filepath\.Glob(/observed(\&counts.globs, filepath.Glob)(/g' \
            "$file" > "$file.tmp"
        mv "$file.tmp" "$file"
    done
    cp probe/*_test.go "$root/internal/follow"
    PROBE_REV="$revision" go -C "$root" test -timeout 15m -count=1 -v -run '^TestTemporaryComparison$' ./internal/follow
done
