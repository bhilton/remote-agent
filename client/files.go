package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Types of what a path can name.
const (
	// FileTypeFile is a regular file.
	FileTypeFile = "file"
	// FileTypeDirectory is a directory.
	FileTypeDirectory = "directory"
	// FileTypeSymlink is a symbolic link. Only a listing reports one.
	FileTypeSymlink = "symlink"
	// FileTypeOther is anything else, such as a device or a socket.
	FileTypeOther = "other"
)

// FileInfo describes what a path on the agent's machine names.
type FileInfo struct {
	// Path is the absolute path cleaned using the target OS rules.
	Path string `json:"path"`
	// Type is FileTypeFile, FileTypeDirectory, FileTypeSymlink or
	// FileTypeOther.
	Type string `json:"type"`
	// Size is the number of bytes of a regular file, and zero for
	// everything else.
	Size int64 `json:"size"`
	// ModifiedAt is when the content last changed.
	ModifiedAt time.Time `json:"modified_at"`
	// Mode is the permission bits as an octal number, such as "0644". It
	// is empty when the agent runs on Windows.
	Mode string `json:"mode"`
	// Error says, in a recursive listing, why the entries of this directory
	// are missing. It is empty otherwise.
	Error string `json:"error"`
}

// filePath returns the query that names a path.
func filePath(path string) url.Values {
	return url.Values{"path": {path}}
}

// ReadFileOptions says which part of a file to read.
type ReadFileOptions struct {
	// Offset is the number of bytes to leave out at the start.
	Offset int64
	// Follow keeps the read open: bytes arrive as they are appended to the
	// file.
	Follow bool
}

// ReadFile reads the content of a regular file (GET /v1/files/content). The
// caller closes the returned reader. The bytes are exactly those of the
// file.
//
// Without Follow the size at open bounds the response. An in-place rewrite
// can change unread bytes. Keep the source stable throughout a download.
// If the connection breaks early, Read returns an error other than io.EOF.
// To resume, call ReadFile again with Offset set to the total bytes retained.
//
// With Follow the reader never ends with io.EOF. It ends with another error
// when the connection breaks, the agent stops, or the file is truncated,
// written anew, renamed, replaced or removed. Use Follow to get past a rotation.
func (c *Client) ReadFile(ctx context.Context, path string, opts ReadFileOptions) (io.ReadCloser, error) {
	query := filePath(path)
	if opts.Offset != 0 {
		query.Set("offset", strconv.FormatInt(opts.Offset, 10))
	}
	if opts.Follow {
		query.Set("follow", "true")
	}
	return c.stream(ctx, "/v1/files/content", query, nil, "application/octet-stream")
}

// WriteFileOptions says how an uploaded file is written.
type WriteFileOptions struct {
	// Mode, when not zero, is the permission bits of the file, at most
	// 0777. Without it a file that is replaced keeps its bits and a new
	// file gets 0644. It has no effect when the agent runs on Windows.
	Mode fs.FileMode
	// CreateParents creates missing parent directories. Mode applies only
	// to the file. Created directories can remain after a failed upload.
	CreateParents bool
}

// WrittenFile describes a file after an upload.
type WrittenFile struct {
	FileInfo
	// SHA256 is the checksum of the bytes written, as 64 hexadecimal digits.
	// Compare it with the checksum of the bytes sent to verify the upload.
	SHA256 string `json:"sha256"`
}

// WriteFile creates or replaces a file with the content
// (PUT /v1/files/content). created is false when it replaced a file.
//
// A reader on the agent's machine finds the old file or the new one, never
// a partial upload. The directory must exist unless CreateParents is set.
// An error can occur after replacement, including when the agent reads
// back metadata. Retry only with identical content and options while
// controlling the destination.
// A retry can return created false even if the first call created the file.
//
// An upload replaces a symbolic link and leaves its target unchanged.
// If the link led to a regular file, created is false. As for any replaced
// file, the upload inherits its permission bits unless Mode is given, and
// on Unix its owner and group where permitted. A dangling link becomes a
// new file and created is true. A link to a directory is refused with
// the code "not_a_file".
func (c *Client) WriteFile(ctx context.Context, path string, content io.Reader, opts WriteFileOptions) (written *WrittenFile, created bool, err error) {
	query := filePath(path)
	if opts.CreateParents {
		query.Set("create_parents", "true")
	}
	if opts.Mode != 0 {
		query.Set("mode", fmt.Sprintf("%04o", opts.Mode.Perm()))
	}
	if content == nil {
		content = http.NoBody
	}
	response, err := c.send(ctx, http.MethodPut, "/v1/files/content", query, content, "application/json", "application/octet-stream")
	if err != nil {
		return nil, false, err
	}
	written = &WrittenFile{}
	status, err := decodeJSON(response, http.MethodPut, "/v1/files/content", written)
	if err != nil {
		return nil, false, err
	}
	return written, status == http.StatusCreated, nil
}

// FilesystemSpace holds current byte counts reported to the agent account.
// Both counts may reflect quotas.
type FilesystemSpace struct {
	// TotalBytes is the reported filesystem capacity.
	TotalBytes uint64 `json:"total_bytes"`
	// AvailableBytes is the space available to the agent, possibly zero.
	AvailableBytes uint64 `json:"available_bytes"`
}

// FilesystemSpace queries the filesystem serving an existing absolute
// directory (GET /v1/files/space). It follows links and reserves no space.
func (c *Client) FilesystemSpace(ctx context.Context, path string) (*FilesystemSpace, error) {
	var space FilesystemSpace
	if err := c.getJSON(ctx, "/v1/files/space", filePath(path), &space); err != nil {
		return nil, err
	}
	return &space, nil
}

// StatFile describes what a path names (GET /v1/files/stat). A symbolic
// link is followed. Nothing at the path is the error code "file_not_found".
func (c *Client) StatFile(ctx context.Context, path string) (*FileInfo, error) {
	var info FileInfo
	if err := c.getJSON(ctx, "/v1/files/stat", filePath(path), &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// ListFilesOptions says what a listing holds.
type ListFilesOptions struct {
	// Recursive also lists what is in the directories, at every depth.
	Recursive bool
}

// ListFiles lists a directory (GET /v1/files/list): a directory before what
// is in it, and the entries of one directory in the order of their names.
// Symbolic links are listed and not followed.
//
// The whole listing is held in memory, so a recursive listing is as large
// as the tree.
func (c *Client) ListFiles(ctx context.Context, path string, opts ListFilesOptions) ([]FileInfo, error) {
	query := filePath(path)
	if opts.Recursive {
		query.Set("recursive", "true")
	}
	body, err := c.stream(ctx, "/v1/files/list", query, nil, "application/json")
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var list struct {
		Entries []FileInfo `json:"entries"`
	}
	// A listing that broke off is not valid JSON, so it cannot be mistaken
	// for a complete one.
	if err := json.NewDecoder(body).Decode(&list); err != nil {
		return nil, fmt.Errorf("client: GET /v1/files/list: decoding the response: %w", err)
	}
	return list.Entries, nil
}

// FileChecksum is the checksum of a file.
type FileChecksum struct {
	// Path is the absolute path cleaned using the target OS rules.
	Path string `json:"path"`
	// Size is the number of bytes that were read.
	Size int64 `json:"size"`
	// SHA256 is the checksum as 64 hexadecimal digits.
	SHA256 string `json:"sha256"`
}

// ChecksumFile returns the SHA-256 checksum of a file
// (GET /v1/files/checksum). The agent reads the whole file for it, so the
// call takes as long as that does; the HTTP client must allow it.
func (c *Client) ChecksumFile(ctx context.Context, path string) (*FileChecksum, error) {
	var sum FileChecksum
	if err := c.getJSON(ctx, "/v1/files/checksum", filePath(path), &sum); err != nil {
		return nil, err
	}
	return &sum, nil
}

// ArchiveDirectory reads a directory tree as one tar archive
// (GET /v1/files/archive). The caller closes the returned reader. Names in
// the archive are relative to the directory.
//
// Collect from a stable tree. A disappearing entry can be omitted.
// Read through the end of the response to detect transfer errors.
// An interrupted archive must be requested again from the beginning.
func (c *Client) ArchiveDirectory(ctx context.Context, path string) (io.ReadCloser, error) {
	return c.ArchiveDirectoryWithOptions(ctx, path, ArchiveDirectoryOptions{})
}

// ArchiveDirectoryOptions selects tar members by case-sensitive names
// relative to the directory. Use / on every platform. Patterns containing
// backslashes are invalid. A whole ** component matches zero or more
// components, so logs/** selects logs and its tree.
type ArchiveDirectoryOptions struct {
	// Include selects the union of the patterns. An empty list selects all.
	Include []string
	// Exclude overrides Include. An excluded directory prunes its subtree.
	Exclude []string
}

// ArchiveDirectoryWithOptions streams selected entries as in ArchiveDirectory.
// A root symlink is followed. Selected child symlinks are stored as links.
// No matches produce an empty tar. Check the members required by the caller.
func (c *Client) ArchiveDirectoryWithOptions(ctx context.Context, path string, opts ArchiveDirectoryOptions) (io.ReadCloser, error) {
	query := filePath(path)
	query["include"] = opts.Include
	query["exclude"] = opts.Exclude
	return c.stream(ctx, "/v1/files/archive", query, nil, "application/x-tar")
}

// MakeDirectory creates a directory together with every missing directory
// above it (POST /v1/files/mkdir). created is false when the directory was
// there already.
func (c *Client) MakeDirectory(ctx context.Context, path string) (info *FileInfo, created bool, err error) {
	return c.MakeDirectoryWithOptions(ctx, path, MakeDirectoryOptions{})
}

// MakeDirectoryOptions selects how to create the final directory.
type MakeDirectoryOptions struct {
	// Exclusive requires a fresh name. Any existing entry, even a dangling
	// symbolic link, causes a 409 already_exists error.
	Exclusive bool `json:"exclusive,omitempty"`
}

// MakeDirectoryWithOptions creates missing parents and returns directory
// metadata and whether the directory was created. After a lost reply to
// an exclusive request, a conflict cannot identify the original creator.
func (c *Client) MakeDirectoryWithOptions(ctx context.Context, path string, options MakeDirectoryOptions) (info *FileInfo, created bool, err error) {
	info = &FileInfo{}
	var body any
	if options.Exclusive {
		body = options
	}
	status, err := c.doJSON(ctx, http.MethodPost, "/v1/files/mkdir", filePath(path), body, info)
	if err != nil {
		return nil, false, err
	}
	return info, status == http.StatusCreated, nil
}

// RemoveFile removes a file, a symbolic link or an empty directory
// (DELETE /v1/files). With recursive a directory is removed with everything
// in it; without it, a directory that holds something is refused with the
// code "directory_not_empty". Nothing at the path is the code
// "file_not_found".
func (c *Client) RemoveFile(ctx context.Context, path string, recursive bool) error {
	query := filePath(path)
	if recursive {
		query.Set("recursive", "true")
	}
	_, err := c.doJSON(ctx, http.MethodDelete, "/v1/files", query, nil, nil)
	return err
}
