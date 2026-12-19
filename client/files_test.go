package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const writtenFile = `{"path":"/srv/a.bin","type":"file","size":3,"modified_at":"2026-12-07T10:15:00Z","mode":"0640",
	"sha256":"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad","added_later":1}`

func TestWriteFile(t *testing.T) {
	for status, wantCreated := range map[int]bool{http.StatusCreated: true, http.StatusOK: false} {
		c, seen := serverRecording(t, status, writtenFile)
		written, created, err := c.WriteFile(context.Background(), "/srv/a b.bin", strings.NewReader("abc"), WriteFileOptions{Mode: 0o640, CreateParents: true})
		if err != nil {
			t.Fatal(err)
		}
		if created != wantCreated || written.Size != 3 || written.Mode != "0640" || !strings.HasPrefix(written.SHA256, "ba78") {
			t.Errorf("status %d: got %+v, created %v", status, written, created)
		}
		request := <-seen
		query, _ := url.ParseQuery(request.query)
		if request.method != http.MethodPut || request.path != "/v1/files/content" || request.body != "abc" || request.contentType != "application/octet-stream" {
			t.Errorf("the request was %+v", request)
		}
		if query.Get("path") != "/srv/a b.bin" || query.Get("mode") != "0640" || query.Get("create_parents") != "true" || len(query) != 3 {
			t.Errorf("the query was %q", request.query)
		}
	}
}

// Without options nothing but the path is sent, so that the agent's
// defaults apply.
func TestFileRequestsSendOnlyWhatIsAsked(t *testing.T) {
	c, seen := serverRecording(t, http.StatusOK, writtenFile)
	ctx := context.Background()
	if _, _, err := c.WriteFile(ctx, "/a", nil, WriteFileOptions{}); err != nil {
		t.Fatal(err)
	}
	if reader, err := c.ReadFile(ctx, "/a", ReadFileOptions{}); err == nil {
		_ = reader.Close()
	}
	if err := c.RemoveFile(ctx, "/a", false); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if request := <-seen; request.query != "path=%2Fa" {
			t.Errorf("%s %s was sent with the query %q, want the path alone", request.method, request.path, request.query)
		}
	}
	if reader, err := c.ReadFile(ctx, "/a", ReadFileOptions{Offset: 7, Follow: true}); err == nil {
		_ = reader.Close()
	}
	if request := <-seen; request.query != "follow=true&offset=7&path=%2Fa" || request.accept != "application/octet-stream" {
		t.Errorf("a followed read was sent as %+v", request)
	}
	if err := c.RemoveFile(ctx, "/a", true); err != nil {
		t.Fatal(err)
	}
	if request := <-seen; request.method != http.MethodDelete || request.path != "/v1/files" || request.query != "path=%2Fa&recursive=true" {
		t.Errorf("a recursive removal was sent as %+v", request)
	}
}

// A refusal of a request for a stream is the agent's error, not a stream
// that holds the error text.
func TestReadFileReturnsTheAgentsError(t *testing.T) {
	c, _ := serverRecording(t, http.StatusNotFound, `{"error":{"code":"file_not_found","message":"nothing there"}}`)
	_, err := c.ReadFile(context.Background(), "/a", ReadFileOptions{})
	var response *Error
	if !errors.As(err, &response) || response.Code != "file_not_found" || response.StatusCode != http.StatusNotFound {
		t.Errorf("got %v, want the agent's error", err)
	}
	_, err = c.ArchiveDirectory(context.Background(), "/a")
	if !errors.As(err, &response) || response.Code != "file_not_found" {
		t.Errorf("got %v, want the agent's error", err)
	}
}

func TestListFiles(t *testing.T) {
	c, seen := serverRecording(t, http.StatusOK, `{"entries":[{"path":"/d/a","type":"file","size":2,"modified_at":"2026-12-07T10:15:00Z"},
		{"path":"/d/b","type":"directory","size":0,"modified_at":"2026-12-07T10:15:00Z","error":"denied"}]}`)
	entries, err := c.ListFiles(context.Background(), "/d", ListFilesOptions{Recursive: true})
	if err != nil || len(entries) != 2 || entries[0].Size != 2 || entries[1].Type != FileTypeDirectory || entries[1].Error != "denied" {
		t.Errorf("got %+v (%v)", entries, err)
	}
	if request := <-seen; request.query != "path=%2Fd&recursive=true" {
		t.Errorf("the query was %q", request.query)
	}
}

// The agent cuts a listing short when it fails on the way. What arrived
// must not pass for the whole listing.
func TestListFilesRefusesAListingThatBrokeOff(t *testing.T) {
	c, _ := serverRecording(t, http.StatusOK, `{"entries":[{"path":"/d/a","type":"file","size":2,"modified_at":"2026-12-07T10:15:00Z"},`)
	if entries, err := c.ListFiles(context.Background(), "/d", ListFilesOptions{}); err == nil {
		t.Errorf("a listing that broke off was returned as %+v", entries)
	}
}

func TestExclusiveDirectoryConflict(t *testing.T) {
	c, seen := serverRecording(t, http.StatusConflict, `{"error":{"code":"already_exists","message":"occupied"}}`)
	info, created, err := c.MakeDirectoryWithOptions(t.Context(), "/d", MakeDirectoryOptions{Exclusive: true})
	var response *Error
	if info != nil || created || !errors.As(err, &response) || response.StatusCode != http.StatusConflict || response.Code != "already_exists" {
		t.Fatalf("got %+v, created %v (%v), want already_exists", info, created, err)
	}
	request := <-seen
	if request.method != http.MethodPost || request.path != "/v1/files/mkdir" || request.query != "path=%2Fd" ||
		request.contentType != "application/json" || request.body != `{"exclusive":true}` {
		t.Errorf("the request was %+v", request)
	}
}

func TestMakeDirectory(t *testing.T) {
	for status, wantCreated := range map[int]bool{http.StatusCreated: true, http.StatusOK: false} {
		c, seen := serverRecording(t, status, `{"path":"/d","type":"directory","size":0,"modified_at":"2026-12-07T10:15:00Z"}`)
		info, created, err := c.MakeDirectory(context.Background(), "/d")
		if err != nil || created != wantCreated || info.Type != FileTypeDirectory {
			t.Errorf("status %d: got %+v, created %v (%v)", status, info, created, err)
		}
		if request := <-seen; request.method != http.MethodPost || request.path != "/v1/files/mkdir" || request.body != "" {
			t.Errorf("the request was %+v", request)
		}
	}
}

// frames is a follow response: two groups, the first with data that looks
// like a frame itself.
const frames = `{"event":"found","file":1,"path":"/l/a.log","offset":0}` + "\n" +
	`{"event":"data","file":1,"offset":0,"len":18}` + "\n" +
	`{"event":"cursor"}` + // the bytes of the file; no line feed belongs to them
	`{"event":"cursor","cursor":"c1"}` + "\n" +
	`{"event":"later","file":1,"added":true}` + "\n" +
	`{"event":"removed","file":1,"offset":18}` + "\n" +
	`{"event":"cursor","cursor":"c2"}` + "\n"

func TestFollowReadsBatches(t *testing.T) {
	c, seen := serverRecording(t, http.StatusOK, frames)
	stream, err := c.Follow(context.Background(), FollowOptions{Paths: []string{"/l/*.log", "/m/x"}, Cursor: "c0", Once: true})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if request := <-seen; request.query != "cursor=c0&once=true&path=%2Fl%2F%2A.log&path=%2Fm%2Fx" || request.accept != "application/vnd.remote-agent.follow" {
		t.Errorf("the request was %+v", request)
	}
	first, err := stream.Next()
	if err != nil || first.Cursor != "c1" || len(first.Events) != 2 {
		t.Fatalf("the first batch is %+v (%v)", first, err)
	}
	if found := first.Events[0]; found.Event != FollowFound || found.File != 1 || found.Path != "/l/a.log" {
		t.Errorf("the first event is %+v", found)
	}
	if data := first.Events[1]; data.Event != FollowData || string(data.Data) != `{"event":"cursor"}` || data.Offset != 0 {
		t.Errorf("the data event is %+v with %q", data, data.Data)
	}
	// An event of a later version is handed on for the caller to skip.
	second, err := stream.Next()
	if err != nil || second.Cursor != "c2" || len(second.Events) != 2 || second.Events[0].Event != "later" || second.Events[1].Offset != 18 {
		t.Fatalf("the second batch is %+v (%v)", second, err)
	}
	if _, err := stream.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("after the last batch: %v, want io.EOF", err)
	}
}

// A batch counts only when its cursor has arrived. Events of a batch that
// broke off are delivered again from the cursor before it, so handing them
// on would deliver them twice.
func TestFollowDropsABatchThatBrokeOff(t *testing.T) {
	whole := strings.Index(frames, `{"event":"later"`)
	cuts := map[string]int{
		"after an event":      strings.Index(frames, `{"event":"cursor","cursor":"c2"}`),
		"inside a line":       whole + 10,
		"inside the data":     strings.Index(frames, `{"event":"cursor"}`) + 5,
		"after the data line": strings.Index(frames, `{"event":"cursor"}`),
	}
	for name, cut := range cuts {
		c, _ := serverRecording(t, http.StatusOK, frames[:cut])
		stream, err := c.Follow(context.Background(), FollowOptions{Paths: []string{"/l/a.log"}})
		if err != nil {
			t.Fatal(err)
		}
		var cursors []string
		for {
			batch, err := stream.Next()
			if err != nil {
				if errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Errorf("%s: the stream ended with io.EOF, as if it were complete", name)
				}
				break
			}
			cursors = append(cursors, batch.Cursor)
		}
		_ = stream.Close()
		want := 1
		if cut < whole {
			want = 0
		}
		if len(cursors) != want {
			t.Errorf("%s: %d batches were returned (%q), want %d", name, len(cursors), cursors, want)
		}
	}
}

func TestFollowRefusesFramesItCannotRead(t *testing.T) {
	for name, body := range map[string]string{
		"a line that is not JSON": "found /l/a.log\n",
		"a length below zero":     `{"event":"data","file":1,"len":-4}` + "\n",
		"a length without end":    `{"event":"data","file":1,"len":99999999999}` + "\n",
	} {
		c, _ := serverRecording(t, http.StatusOK, body)
		stream, err := c.Follow(context.Background(), FollowOptions{Paths: []string{"/l/a.log"}})
		if err != nil {
			t.Fatal(err)
		}
		if batch, err := stream.Next(); err == nil || errors.Is(err, io.EOF) {
			t.Errorf("%s: got %+v (%v), want an error that is not the end", name, batch, err)
		}
		_ = stream.Close()
	}
}

func TestFollowStartAtEnd(t *testing.T) {
	for start, want := range map[bool]string{false: "once=true&path=%2Fa", true: "once=true&path=%2Fa&start=end"} {
		c, seen := serverRecording(t, http.StatusOK, "")
		stream, err := c.Follow(t.Context(), FollowOptions{Paths: []string{"/a"}, Once: true, StartAtEnd: start})
		if err != nil {
			t.Fatal(err)
		}
		stream.Close()
		if got := (<-seen).query; got != want {
			t.Errorf("StartAtEnd=%t sent %q, want %q", start, got, want)
		}
	}
}

func TestArchiveDirectoryQuery(t *testing.T) {
	c, seen := serverRecording(t, http.StatusOK, "")
	body, err := c.ArchiveDirectory(t.Context(), "/a")
	if err != nil {
		t.Fatal(err)
	}
	body.Close()
	if got := (<-seen).query; got != "path=%2Fa" {
		t.Errorf("unfiltered archive sent %q, want the path alone", got)
	}

	body, err = c.ArchiveDirectoryWithOptions(t.Context(), "/a", ArchiveDirectoryOptions{
		Include: []string{"**/a b+?.log", "a&b"},
		Exclude: []string{"x#y", "[a-z]%"},
	})
	if err != nil {
		t.Fatal(err)
	}
	body.Close()
	want := "exclude=x%23y&exclude=%5Ba-z%5D%25&include=%2A%2A%2Fa+b%2B%3F.log&include=a%26b&path=%2Fa"
	if got := <-seen; got.query != want || got.method != http.MethodGet || got.path != "/v1/files/archive" || got.accept != "application/x-tar" {
		t.Errorf("archive sent %+v, want GET /v1/files/archive?%s accepting application/x-tar", got, want)
	}
}
