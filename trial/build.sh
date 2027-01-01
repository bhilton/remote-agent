set -eu
# Generate private methods directly from the production functions. Keep retry
# and cleanup policy identical and leave the original package untouched.
out=internal/state/matched_test.go
src=internal/state/listen.go
cp trial/matched.go.txt "$out"
sed -n -e '/^func WriteFileAtomic(/,/^}/p' -e '/^func WriteFileDurable(/,/^}/p' -e '/^func writeFile(/,/^}/p' -e '/^func RenameReplacing(/,/^}/p' "$src" |
sed -e 's/^func /func (w *write) /' -e 's/return writeFile(/return w.writeFile(/' -e 's/if err := RenameReplacing(/if err := w.publish(/' -e 's/err := os.Rename(/err := w.attempt(/' >> "$out"
gofmt -w "$out"
