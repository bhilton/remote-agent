set -eu
cp trial/trace.go.txt internal/state/trace_windows.go
cp trial/probe.go.txt internal/state/probe_windows_test.go
sed -e 's/if err := RenameReplacing(temporary, path)/if err := publication(temporary, path)/' -e 's/err := os.Rename(from, to)/err := observe(from, to)/' internal/state/listen.go > trial/listen.go.txt
cp trial/listen.go.txt internal/state/listen.go
