package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/internal/files"
	"github.com/bhilton/remote-agent/internal/follow"
)

// fileBody describes what a path names.
type fileBody struct {
	Path       string    `json:"path"`
	Type       string    `json:"type"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modified_at"`
	// Mode is left out on Windows, which has no permission bits.
	Mode string `json:"mode,omitempty"`
	// Error is only ever set in a listing, for a directory whose entries
	// are missing.
	Error string `json:"error,omitempty"`
}

func fileBodyOf(info files.Info) fileBody {
	return fileBody{
		Path:       info.Path,
		Type:       info.Type,
		Size:       info.Size,
		ModifiedAt: info.ModifiedAt,
		Mode:       info.Mode,
		Error:      info.Problem,
	}
}

// writtenBody is the answer to an upload.
type writtenBody struct {
	fileBody
	SHA256 string `json:"sha256"`
}

// checksumBody is the body of GET /v1/files/checksum.
type checksumBody struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// failFile answers a request with the response that belongs to an error of
// the files and follow packages.
//
// It is separate from fail on purpose. Here an error that says "does not
// exist" is about a path the client named. In fail it would be about a file
// of the agent's own, which is the agent's failure.
func (a *api) failFile(w http.ResponseWriter, err error) {
	if errors.Is(err, follow.ErrCursor) {
		writeError(w, http.StatusBadRequest, codeInvalidCursor, err.Error())
		return
	}
	switch files.KindOf(err) {
	case files.KindInvalid:
		writeError(w, http.StatusBadRequest, codeInvalidRequest, err.Error())
	case files.KindNotFound:
		writeError(w, http.StatusNotFound, codeFileNotFound, err.Error())
	case files.KindDenied:
		writeError(w, http.StatusForbidden, codePermissionDenied, err.Error())
	case files.KindNotAFile:
		writeError(w, http.StatusConflict, codeNotAFile, err.Error())
	case files.KindNotADirectory:
		writeError(w, http.StatusConflict, codeNotADirectory, err.Error())
	case files.KindNotEmpty:
		writeError(w, http.StatusConflict, codeDirectoryNotEmpty, err.Error())
	case files.KindInUse:
		writeError(w, http.StatusConflict, codeFileInUse, err.Error())
	case files.KindChecksum:
		writeError(w, http.StatusUnprocessableEntity, codeChecksumMismatch, err.Error())
	default:
		a.failFileOther(w, err)
	}
}

// failFileOther answers a file request that failed for a reason with no
// code of its own, such as a full disk or a device that reports an error.
//
// The message is the operating system's, unlike the one for a failure of
// the agent's own (internalMessage). It names the path the client sent and
// nothing of the agent's, and a client that fills a disk has to be able to
// see that it did.
func (a *api) failFileOther(w http.ResponseWriter, err error) {
	if answerKnown(w, err) {
		return
	}
	a.log.Error("file request failed", "error", err.Error())
	writeError(w, http.StatusInternalServerError, codeInternal, err.Error())
}

// pathOf returns the path that a request names in its "path" parameter.
func pathOf(query url.Values) (string, error) {
	path, given, err := single(query, "path")
	if err != nil {
		return "", err
	}
	if !given {
		return "", invalidRequest("the query parameter \"path\" is missing")
	}
	return files.CleanPath(path)
}

// fileRequest reads the query of a request that names one path.
func fileRequest(r *http.Request, known ...string) (query url.Values, path string, err error) {
	if query, err = queryOf(r, append(known, "path")...); err != nil {
		return nil, "", err
	}
	path, err = pathOf(query)
	return query, path, err
}

// statFile is GET /v1/files/stat.
func (a *api) statFile(w http.ResponseWriter, r *http.Request) {
	_, path, err := fileRequest(r)
	if err != nil {
		a.failFile(w, err)
		return
	}
	info, err := files.Stat(path)
	if err != nil {
		a.failFile(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fileBodyOf(info))
}

// checksumFile is GET /v1/files/checksum. It reads the whole file, so the
// answer takes as long as that does.
func (a *api) checksumFile(w http.ResponseWriter, r *http.Request) {
	_, path, err := fileRequest(r)
	if err != nil {
		a.failFile(w, err)
		return
	}
	size, sum, err := files.Checksum(r.Context(), path)
	if err != nil {
		a.failFile(w, err)
		return
	}
	writeJSON(w, http.StatusOK, checksumBody{Path: path, Size: size, SHA256: sum})
}

// makeDirectory is POST /v1/files/mkdir. The status is 201 when the
// directory was created and 200 when it was there already.
func (a *api) makeDirectory(w http.ResponseWriter, r *http.Request) {
	_, path, err := fileRequest(r)
	if err == nil {
		err = decodeNoParameters(w, r)
	}
	if err != nil {
		a.failFile(w, err)
		return
	}
	info, created, err := files.MakeDirectory(path)
	if err != nil {
		a.failFile(w, err)
		return
	}
	writeJSON(w, createdOrOK(created), fileBodyOf(info))
}

func createdOrOK(created bool) int {
	if created {
		return http.StatusCreated
	}
	return http.StatusOK
}

// deleteFile is DELETE /v1/files.
func (a *api) deleteFile(w http.ResponseWriter, r *http.Request) {
	query, path, err := fileRequest(r, "recursive")
	if err != nil {
		a.failFile(w, err)
		return
	}
	recursive, err := booleanParameter(query, "recursive")
	if err != nil {
		a.failFile(w, err)
		return
	}
	if err := files.Remove(path, recursive); err != nil {
		a.failFile(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// putFileContent is PUT /v1/files/content. The body is the content. The
// status is 201 when the file is new and 200 when it replaced one.
func (a *api) putFileContent(w http.ResponseWriter, r *http.Request) {
	query, path, err := fileRequest(r, "sha256", "mode")
	if err != nil {
		a.failFile(w, err)
		return
	}
	opts, err := writeOptionsOf(query)
	if err != nil {
		a.failFile(w, err)
		return
	}
	body := &receivedBody{from: r.Body}
	written, err := files.Write(path, body, opts)
	if err != nil {
		if body.failure != nil {
			// The content did not arrive: the client ended it early, the
			// connection broke or the client stopped sending. Nothing is
			// wrong with the agent or the disk, so this is not answered or
			// logged as a failure of theirs. A body that stopped arriving
			// keeps its own error: it is answered with 408, which tells the
			// client that it can send the request again.
			err = invalidRequest("the content did not arrive in full: %v", body.failure)
			if stalled(body.failure) {
				err = body.failure
			}
		}
		a.failFile(w, err)
		return
	}
	writeJSON(w, createdOrOK(written.Created), writtenBody{fileBody: fileBodyOf(written.Info), SHA256: written.SHA256})
}

// receivedBody reads the body of a request and keeps the error that ended
// it early, if one did.
//
// Whoever copies the body to disk returns one error for everything that can
// go wrong, and an error of reading the request looks like any other there.
// It has to be told apart: it is the client's failure and every other one is
// the agent's or the disk's.
type receivedBody struct {
	from    io.Reader
	failure error
}

func (b *receivedBody) Read(buffer []byte) (int, error) {
	n, err := b.from.Read(buffer)
	if err != nil && err != io.EOF {
		b.failure = err
	}
	return n, err
}

// writeOptionsOf reads the optional parameters of an upload.
func writeOptionsOf(query url.Values) (files.WriteOptions, error) {
	var opts files.WriteOptions
	sum, _, err := single(query, "sha256")
	if err != nil {
		return opts, err
	}
	if sum != "" && (len(sum) != 64 || strings.Trim(strings.ToLower(sum), "0123456789abcdef") != "") {
		return opts, invalidRequest("sha256: %q must be 64 hexadecimal digits", sum)
	}
	opts.SHA256 = sum
	mode, given, err := single(query, "mode")
	if err != nil || !given {
		return opts, err
	}
	bits, err := strconv.ParseUint(mode, 8, 32)
	if err != nil || bits > 0o777 || len(mode) < 3 || len(mode) > 4 {
		return opts, invalidRequest("mode: %q must be permission bits as an octal number, such as 0644", mode)
	}
	perm := fs.FileMode(bits)
	opts.Mode = &perm
	return opts, nil
}

// listFiles is GET /v1/files/list. The entries are written as they are
// found, so a large tree is never held in memory.
func (a *api) listFiles(w http.ResponseWriter, r *http.Request) {
	query, path, err := fileRequest(r, "recursive", "glob")
	if err != nil {
		a.failFile(w, err)
		return
	}
	recursive, err := booleanParameter(query, "recursive")
	if err != nil {
		a.failFile(w, err)
		return
	}
	glob, _, err := single(query, "glob")
	if err != nil {
		a.failFile(w, err)
		return
	}
	listing, err := files.OpenListing(path, files.ListOptions{Recursive: recursive, Glob: glob})
	if err != nil {
		a.failFile(w, err)
		return
	}
	if err := writeListing(w, listing); err != nil {
		a.breakOff("list", path, err)
	}
}

// writeListing writes {"entries":[...]} one entry at a time.
func writeListing(w http.ResponseWriter, listing *files.Listing) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte(`{"entries":[`)); err != nil {
		return err
	}
	separator := ""
	err := listing.Each(func(info files.Info) error {
		entry, err := json.Marshal(fileBodyOf(info))
		if err != nil {
			return err
		}
		_, err = w.Write(append([]byte(separator), entry...))
		separator = ","
		return err
	})
	if err != nil {
		return err
	}
	_, err = w.Write([]byte("]}\n"))
	return err
}

// breakOff ends a response whose status is already sent and that cannot be
// completed. The server cuts the connection, so the client sees a response
// that broke off and not one that looks complete. The reason can only go
// to the log.
func (a *api) breakOff(what, path string, err error) {
	a.log.Warn("a response was broken off", "request", what, "path", path, "error", err.Error())
	panic(http.ErrAbortHandler)
}

// archiveFiles is GET /v1/files/archive: a directory tree as one tar
// archive.
func (a *api) archiveFiles(w http.ResponseWriter, r *http.Request) {
	_, path, err := fileRequest(r)
	if err != nil {
		a.failFile(w, err)
		return
	}
	archive, err := files.OpenArchive(path)
	if err != nil {
		a.failFile(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.WriteHeader(http.StatusOK)
	if err := archive.WriteTo(r.Context(), w); err != nil {
		a.breakOff("archive", path, err)
	}
}
