package files

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Archive is an opened directory that is ready to be written as one tar
// archive. Opening and writing are two steps for the same reason as in
// Listing.
type Archive struct {
	root    string
	entries []fs.DirEntry
}

// OpenArchive reads the directory at path.
func OpenArchive(path string) (*Archive, error) {
	entries, err := readDirectory(path)
	if err != nil {
		return nil, err
	}
	return &Archive{root: path, entries: entries}, nil
}

// WriteTo writes the tree below the directory to w as a tar archive.
//
// Names are relative to the directory and use forward slashes. The archive
// holds directories, regular files and symbolic links; a link is stored as
// a link and not followed, and anything else is left out. Owners are not
// recorded: they mean nothing on the machine that receives the archive.
//
// A file that grows while it is written is stored with the size it had
// when its turn came. Any file or directory that cannot be read ends the
// archive with an error, so that an archive which arrives complete holds
// the whole tree. What was removed since its directory was read is left
// out.
func (a *Archive) WriteTo(ctx context.Context, w io.Writer) error {
	archive := tar.NewWriter(w)
	if err := a.add(ctx, archive, a.root, "", a.entries); err != nil {
		return err
	}
	return archive.Close()
}

func (a *Archive) add(ctx context.Context, archive *tar.Writer, dir, prefix string, entries []fs.DirEntry) error {
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dir, entry.Name())
		name := prefix + entry.Name()
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		switch typeOf(info.Mode()) {
		case TypeDirectory:
			err = a.addDirectory(ctx, archive, path, name, info)
		case TypeFile:
			err = addFile(ctx, archive, path, name, info)
		case TypeSymlink:
			err = addLink(archive, path, name, info)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// header returns what every kind of entry has in common.
func header(kind byte, name string, info fs.FileInfo) *tar.Header {
	return &tar.Header{
		Typeflag: kind,
		Name:     name,
		Mode:     int64(info.Mode().Perm()),
		// Whole seconds fit the oldest tar format, so the archive needs a
		// newer one only for names and sizes that do not fit it.
		ModTime: info.ModTime().Truncate(time.Second),
	}
}

func (a *Archive) addDirectory(ctx context.Context, archive *tar.Writer, path, name string, info fs.FileInfo) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	if err := archive.WriteHeader(header(tar.TypeDir, name+"/", info)); err != nil {
		return err
	}
	return a.add(ctx, archive, path, name+"/", entries)
}

func addFile(ctx context.Context, archive *tar.Writer, path, name string, info fs.FileInfo) error {
	file, err := Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	held, err := Inspect(file)
	if err != nil {
		return err
	}
	entry := header(tar.TypeReg, name, info)
	// The size of the open file, which is the file that is copied. The size
	// stands in the header before the content, so exactly that many bytes
	// must follow.
	entry.Size = held.Size
	if err := archive.WriteHeader(entry); err != nil {
		return err
	}
	copied, err := io.CopyN(archive, contextReader{ctx: ctx, reader: file}, held.Size)
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: the file shrank from %d to %d bytes while it was archived", path, held.Size, copied)
	}
	return err
}

func addLink(archive *tar.Writer, path, name string, info fs.FileInfo) error {
	target, err := os.Readlink(path)
	if err != nil {
		return err
	}
	entry := header(tar.TypeSymlink, name, info)
	entry.Linkname = filepath.ToSlash(target)
	return archive.WriteHeader(entry)
}
