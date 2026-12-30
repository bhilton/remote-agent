package acceptance

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// A file is created, described, read, replaced and removed through the
// agent, and each step shows on the disk.
func TestFileIsWrittenReadAndRemoved(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	t.Parallel()
	bothModes(t, fileIsWrittenReadAndRemoved)
}

func fileIsWrittenReadAndRemoved(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	t.Run("long-name", func(t *testing.T) {
		checkLongUploadName(t, agent)
	})
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "report.txt")

	before := time.Now().Add(-2 * time.Second)
	written, created := upload(t, agent, path, "first version\n", client.WriteFileOptions{})
	if !created || written.Path != path || written.Type != client.FileTypeFile || written.Size != 14 || written.SHA256 != sumOf("first version\n") {
		t.Fatalf("the upload answered %+v (created: %v), want a new file of 14 bytes with its checksum", written, created)
	}
	if written.ModifiedAt.Before(before) || written.ModifiedAt.After(time.Now().Add(2*time.Second)) {
		t.Errorf("the upload reports the time %s, want about now", written.ModifiedAt)
	}
	requireLocal(t, path, "first version\n")

	info, err := agent.Client.StatFile(ctx, path)
	if err != nil || info.Path != path || info.Type != client.FileTypeFile || info.Size != 14 {
		t.Fatalf("stat answered %+v (%v), want the file of 14 bytes", info, err)
	}
	if (info.Mode == "") != (runtime.GOOS == "windows") {
		t.Errorf("stat reports the mode %q; it is left out on Windows only", info.Mode)
	}
	if got := download(t, agent, path, 0); got != "first version\n" {
		t.Errorf("read %q, want what was written", got)
	}
	sum, err := agent.Client.ChecksumFile(ctx, path)
	if err != nil || sum.Path != path || sum.Size != 14 || sum.SHA256 != sumOf("first version\n") {
		t.Errorf("the checksum is %+v (%v), want that of the content", sum, err)
	}

	// Replacing. The answer holds the checksum of what was written, which
	// is what a careful client compares with its own.
	written, created = upload(t, agent, path, "second", client.WriteFileOptions{})
	if created || written.Size != 6 || written.SHA256 != sumOf("second") {
		t.Fatalf("the second upload answered %+v (created: %v), want a replaced file of 6 bytes", written, created)
	}
	requireLocal(t, path, "second")
	// An empty file is a file.
	if written, _ = upload(t, agent, path, "", client.WriteFileOptions{}); written.Size != 0 || written.SHA256 != sumOf("") {
		t.Errorf("the empty upload answered %+v", written)
	}
	if got := download(t, agent, path, 0); got != "" {
		t.Errorf("read %q from the empty file", got)
	}

	if err := agent.Client.RemoveFile(ctx, path, false); err != nil {
		t.Fatalf("removing the file: %v", err)
	}
	if exists(path) {
		t.Error("the file is still there after it was removed")
	}
	_, err = agent.Client.StatFile(ctx, path)
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	requireErrorCode(t, agent.Client.RemoveFile(ctx, path, false), http.StatusNotFound, "file_not_found")
}

func checkLongUploadName(t *testing.T, agent *Agent) {
	// A valid destination can leave too little room to extend its name
	// with a temporary suffix. Check the filesystem independently first.
	path := filepath.Join(t.TempDir(), strings.Repeat("a", 250))
	if err := os.WriteFile(path, nil, 0600); err != nil {
		const nameTooLong = syscall.Errno(206) // Windows ERROR_FILENAME_EXCED_RANGE
		if errors.Is(err, syscall.ENAMETOOLONG) || (runtime.GOOS == "windows" && errors.Is(err, nameTooLong)) {
			t.Skipf("filesystem cannot create the destination: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for i, body := range []string{"first", "replacement"} {
		written, created := upload(t, agent, path, body, client.WriteFileOptions{})
		if created != (i == 0) || written.Path != path || written.Size != int64(len(body)) || written.SHA256 != sumOf(body) {
			t.Fatalf("upload %d returned %+v (created %v)", i, written, created)
		}
		if got := download(t, agent, path, 0); got != body {
			t.Fatalf("download got %q, want %q", got, body)
		}
	}
}

// TestUploadCreatesParents checks that one upload can populate a new tree
// without changing the meaning of the creation status on later uploads.
func TestUploadCreatesParents(t *testing.T) {
	covers(t, "FILE-1", "FILE-2", "ADR 0032")
	t.Parallel()
	bothModes(t, uploadCreatesParents)
}

func uploadCreatesParents(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	root := t.TempDir()
	dir := filepath.Join(root, "suite", "input")
	path := filepath.Join(dir, "config")
	opts := client.WriteFileOptions{CreateParents: true, Mode: 0o600}
	written, created := upload(t, agent, path, "", opts)
	if !created || written.Size != 0 || written.SHA256 != sumOf("") {
		t.Fatalf("empty upload answered %+v (created: %v)", written, created)
	}
	requireLocal(t, path, "")
	if runtime.GOOS != "windows" && written.Mode != "0600" {
		t.Errorf("uploaded mode %q, want 0600", written.Mode)
	}

	// Compare with ordinary mkdir so the agent's umask applies to both.
	ctx := context.Background()
	want, _, err := agent.Client.MakeDirectory(ctx, filepath.Join(root, "reference"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := agent.Client.StatFile(ctx, dir); err != nil || got.Mode != want.Mode {
		t.Fatalf("upload parent: %+v (%v), want directory mode %q", got, err, want.Mode)
	}

	sibling := filepath.Join(dir, "other", "keep")
	upload(t, agent, sibling, "untouched", client.WriteFileOptions{CreateParents: true})
	written, created = upload(t, agent, path, "updated", opts)
	if created || written.SHA256 != sumOf("updated") {
		t.Fatalf("replacement answered %+v (created: %v)", written, created)
	}
	requireLocal(t, path, "updated")
	requireLocal(t, sibling, "untouched")

	// A file on the way must survive a request to create the parents.
	_, _, err = agent.Client.WriteFile(ctx, filepath.Join(sibling, "child"), nil, client.WriteFileOptions{CreateParents: true})
	requireFileOnTheWayError(t, err)
	requireLocal(t, sibling, "untouched")
}

// A large download that broke off is resumed from the number of bytes the
// client has: with the offset parameter, as for captured output, or with a
// Range header, as an ordinary download tool does.
func TestDownloadIsResumed(t *testing.T) {
	covers(t, "FILE-2", "LOG-2", "ADR 0032")
	t.Parallel()
	bothModes(t, downloadIsResumed)
}

func downloadIsResumed(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	path := filepath.Join(t.TempDir(), "dump.bin")
	// Every byte value, so that a re-encoded response would show, and more
	// than one buffer of any size in use.
	var content strings.Builder
	for i := range 300_000 {
		content.WriteByte(byte(i % 251))
	}
	want := content.String()
	size := int64(len(want))
	writeLocal(t, path, want)

	for _, offset := range []int64{0, 1, 65_536, size - 1, size} {
		if got := download(t, agent, path, offset); got != want[offset:] {
			t.Errorf("from offset %d: got %d bytes, want the %d bytes from there to the end", offset, len(got), size-offset)
		}
	}
	_, err := agent.Client.ReadFile(context.Background(), path, client.ReadFileOptions{Offset: size + 1})
	requireErrorCode(t, err, http.StatusRequestedRangeNotSatisfiable, "offset_out_of_range")

	query := url.Values{"path": {path}}
	status, header, body := getWithHeader(t, agent, "/v1/files/content", query, nil)
	if status != http.StatusOK || header.Get("Accept-Ranges") != "bytes" || header.Get("Content-Length") != strconv.FormatInt(size, 10) || body != want {
		t.Errorf("a plain read: status %d, Accept-Ranges %q, Content-Length %q, %d bytes; want the file, its length and the offer of ranges",
			status, header.Get("Accept-Ranges"), header.Get("Content-Length"), len(body))
	}
	ranges := map[string]struct {
		contentRange string
		body         string
	}{
		"bytes=100000-":         {"bytes 100000-299999/300000", want[100_000:]},
		"bytes=10-19":           {"bytes 10-19/300000", want[10:20]},
		"bytes=299990-99999999": {"bytes 299990-299999/300000", want[299_990:]},
		"bytes=-7":              {"bytes 299993-299999/300000", want[size-7:]},
	}
	for asked, expected := range ranges {
		status, header, body := getWithHeader(t, agent, "/v1/files/content", query, http.Header{"Range": {asked}})
		if status != http.StatusPartialContent || header.Get("Content-Range") != expected.contentRange || body != expected.body {
			t.Errorf("Range %q: status %d, Content-Range %q, %d bytes; want 206, %q and %d bytes",
				asked, status, header.Get("Content-Range"), len(body), expected.contentRange, len(expected.body))
		}
	}
	status, header, _ = getWithHeader(t, agent, "/v1/files/content", query, http.Header{"Range": {"bytes=300000-"}})
	if status != http.StatusRequestedRangeNotSatisfiable || header.Get("Content-Range") != "bytes */300000" {
		t.Errorf("a range past the end: status %d, Content-Range %q; want 416 and the size", status, header.Get("Content-Range"))
	}
	// A unit the agent does not know is ignored, as HTTP asks.
	if status, _, body := getWithHeader(t, agent, "/v1/files/content", query, http.Header{"Range": {"lines=1-2"}}); status != http.StatusOK || body != want {
		t.Errorf("a range in another unit: status %d and %d bytes, want the whole file", status, len(body))
	}
	for name, refused := range map[string]http.Header{
		"several ranges":   {"Range": {"bytes=0-1,5-6"}},
		"a range reversed": {"Range": {"bytes=9-3"}},
		"no numbers":       {"Range": {"bytes=-"}},
	} {
		if status, _, _ := getWithHeader(t, agent, "/v1/files/content", query, refused); status != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, status)
		}
	}
	both := url.Values{"path": {path}, "offset": {"5"}}
	if status, _, _ := getWithHeader(t, agent, "/v1/files/content", both, http.Header{"Range": {"bytes=5-"}}); status != http.StatusBadRequest {
		t.Errorf("offset and Range together: status %d, want 400", status)
	}
}

// The permission bits of an uploaded file: as asked, kept when a file is
// replaced, and 0644 for a new file otherwise.
func TestUploadSetsThePermissionBits(t *testing.T) {
	covers(t, "FILE-1", "ADR 0032")
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits")
	}
	t.Parallel()
	agent := startAgent(t)
	dir := t.TempDir()

	script := filepath.Join(dir, "run.sh")
	if written, _ := upload(t, agent, script, "#!/bin/sh\n", client.WriteFileOptions{Mode: 0o750}); written.Mode != "0750" {
		t.Errorf("uploaded with mode 0750, the answer says %q", written.Mode)
	}
	if written, _ := upload(t, agent, script, "#!/bin/sh\nexit 0\n", client.WriteFileOptions{}); written.Mode != "0750" {
		t.Errorf("a replaced file has mode %q, want the 0750 it had", written.Mode)
	}
	if info, err := agent.Client.StatFile(context.Background(), script); err != nil || info.Mode != "0750" {
		t.Errorf("stat reports %+v (%v), want mode 0750", info, err)
	}
	plain := filepath.Join(dir, "plain.txt")
	if written, _ := upload(t, agent, plain, "x", client.WriteFileOptions{}); written.Mode != "0644" {
		t.Errorf("a new file without a mode has %q, want 0644", written.Mode)
	}
}

// Windows does not distinguish a file in the middle of a path from a
// missing directory. Unix reports that the file is not a directory.
func requireFileOnTheWayError(t *testing.T, err error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	} else {
		requireErrorCode(t, err, http.StatusConflict, "not_a_directory")
	}
}

// What the agent refuses, and how it says so.
func TestFileRequestsThatAreRefused(t *testing.T) {
	covers(t, "FILE-1", "FILE-3", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	ctx := context.Background()
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	writeLocal(t, file, "content")
	missing := filepath.Join(dir, "missing")

	_, err := agent.Client.ReadFile(ctx, missing, client.ReadFileOptions{})
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	_, err = agent.Client.ReadFile(ctx, missing, client.ReadFileOptions{Follow: true})
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	_, err = agent.Client.ReadFile(ctx, dir, client.ReadFileOptions{})
	requireErrorCode(t, err, http.StatusConflict, "not_a_file")
	_, err = agent.Client.ChecksumFile(ctx, dir)
	requireErrorCode(t, err, http.StatusConflict, "not_a_file")
	_, err = agent.Client.ChecksumFile(ctx, missing)
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	_, err = agent.Client.ListFiles(ctx, file, client.ListFilesOptions{})
	requireErrorCode(t, err, http.StatusConflict, "not_a_directory")
	_, err = agent.Client.ListFiles(ctx, missing, client.ListFilesOptions{})
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	_, err = agent.Client.ArchiveDirectory(ctx, file)
	requireErrorCode(t, err, http.StatusConflict, "not_a_directory")
	_, err = agent.Client.ArchiveDirectory(ctx, missing)
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	// By default the directory of an upload must exist. A directory is not
	// replaced by a file.
	_, _, err = agent.Client.WriteFile(ctx, filepath.Join(missing, "a.txt"), strings.NewReader("x"), client.WriteFileOptions{})
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	_, _, err = agent.Client.WriteFile(ctx, dir, strings.NewReader("x"), client.WriteFileOptions{})
	requireErrorCode(t, err, http.StatusConflict, "not_a_file")
	_, _, err = agent.Client.MakeDirectory(ctx, file)
	requireErrorCode(t, err, http.StatusConflict, "not_a_directory")

	_, err = agent.Client.StatFile(ctx, filepath.Join(file, "below"))
	requireFileOnTheWayError(t, err)

	// A relative path means nothing to a client: the agent's working
	// directory is not part of the API.
	for _, relative := range []string{"a.txt", "./a.txt", "../a.txt", ""} {
		_, err := agent.Client.StatFile(ctx, relative)
		requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
		requireErrorCode(t, agent.Client.RemoveFile(ctx, relative, false), http.StatusBadRequest, "invalid_request")
	}
	// The root of a file system is never removed. The request is sent
	// without recursive, so that an agent that lost this rule would answer
	// that the directory is not empty and remove nothing.
	requireErrorCode(t, agent.Client.RemoveFile(ctx, rootOf(dir), false), http.StatusBadRequest, "invalid_request")

	at := "?path=" + url.QueryEscape(file)
	refused := map[string]struct{ method, path string }{
		"no path":                {http.MethodGet, "/v1/files/stat"},
		"the path twice":         {http.MethodGet, "/v1/files/stat" + at + "&path=" + url.QueryEscape(file)},
		"an unknown parameter":   {http.MethodGet, "/v1/files/stat" + at + "&follow_links=false"},
		"an offset below zero":   {http.MethodGet, "/v1/files/content" + at + "&offset=-1"},
		"an offset that is text": {http.MethodGet, "/v1/files/content" + at + "&offset=end"},
		"follow that is no flag": {http.MethodGet, "/v1/files/content" + at + "&follow=maybe"},
		// Use a matching checksum and pattern so that only the parameter
		// names can account for the refusal.
		"a checksum for an upload": {http.MethodPut, "/v1/files/content" + at + "&sha256=" + sumOf("x")},
		"a pattern for a listing":  {http.MethodGet, "/v1/files/list?path=" + url.QueryEscape(dir) + "&glob=" + url.QueryEscape("*.txt")},
		"a mode that is no octal":  {http.MethodPut, "/v1/files/content" + at + "&mode=rwx"},
		"a mode with more bits":    {http.MethodPut, "/v1/files/content" + at + "&mode=4755"},
		"mkdir with a body":        {http.MethodPost, "/v1/files/mkdir?path=" + url.QueryEscape(filepath.Join(dir, "new"))},
	}
	for name, request := range refused {
		body := ""
		if request.method != http.MethodGet {
			body = "x"
		}
		if status, code := sendRaw(t, agent, request.method, request.path, body); status != http.StatusBadRequest || code != "invalid_request" {
			t.Errorf("%s: status %d with code %q, want 400 invalid_request", name, status, code)
		}
	}
	requireLocal(t, file, "content")
	if names := namesIn(t, dir); len(names) != 1 {
		t.Errorf("the refused requests left %q in the directory, want only a.txt", names)
	}
}

// A followed read of one file delivers what is appended, like followed
// output. It cannot know an end, so it ends abnormally when the file goes
// away, and the client can tell.
func TestFileContentIsFollowed(t *testing.T) {
	covers(t, "LOG-2", "LOG-3", "ADR 0032")
	t.Parallel()
	bothModes(t, fileContentIsFollowed)
}

func fileContentIsFollowed(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	path := filepath.Join(t.TempDir(), "app.log")
	writeLocal(t, path, "skipped,first\n")

	reader, err := agent.Client.ReadFile(context.Background(), path, client.ReadFileOptions{Offset: 8, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	requireNext(t, reader, "first\n")
	appendLocal(t, path, "second\n")
	requireNext(t, reader, "second\n")
	appendLocal(t, path, "third")
	requireNext(t, reader, "third")

	// The agent holds the file open while it follows. The owner of the file
	// can remove it all the same, on Windows too.
	if err := agent.Client.RemoveFile(context.Background(), path, false); err != nil {
		t.Fatalf("removing the file that is followed: %v", err)
	}
	rest, err := io.ReadAll(reader)
	if err == nil || len(rest) != 0 {
		t.Errorf("after the file was removed the followed read delivered %q and ended with %v, want an abnormal end", rest, err)
	}
}
