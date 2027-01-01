package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	maxEntries       = 20000
	maxExpandedBytes = 512 << 20
)

// The project and its wheels share a budget. Counting only the outer ZIP
// would leave the installer's expansion of compressed wheels unbounded.
type archiveBudget struct {
	entries int
	bytes   uint64
}

func (b *archiveBudget) check(ctx context.Context, files []*zip.File) error {
	if len(files) > maxEntries-b.entries {
		return errors.New("too many ZIP entries")
	}
	b.entries += len(files)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.UncompressedSize64 > maxExpandedBytes-b.bytes {
			return errors.New("archive expands beyond limit")
		}
		b.bytes += f.UncompressedSize64
		item := strings.TrimSuffix(f.Name, "/")
		if _, err := filepath.Localize(item); err != nil || item == "." || strings.ContainsAny(item, `\:`) || (!f.Mode().IsRegular() && !f.Mode().IsDir()) {
			return fmt.Errorf("invalid archive entry %q", f.Name)
		}
	}
	return nil
}

func (b *archiveBudget) checkWheel(ctx context.Context, name string) error {
	wheel, err := zip.OpenReader(name)
	if err != nil {
		return err
	}
	defer wheel.Close()
	return b.check(ctx, wheel.File)
}

func unpack(ctx context.Context, dir, name, entry string) error {
	source, err := zip.OpenReader(filepath.Join(dir, name+".zip"))
	if err != nil {
		return err
	}
	defer source.Close()
	var budget archiveBudget
	if err := budget.check(ctx, source.File); err != nil {
		return err
	}
	dest := filepath.Join(dir, name)
	if err := os.Mkdir(dest, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()

	buf := make([]byte, 32<<10)

	required := map[string]bool{"pyproject.toml": true, "uv.lock": true, entry: true}
	hasWheel := false
	for _, f := range source.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := strings.TrimSuffix(f.Name, "/")
		local := filepath.FromSlash(item)
		if f.Mode().IsDir() {
			if entry != "" && item != "wheels" {
				return fmt.Errorf("unexpected project directory %q", item)
			}
			continue
		}
		if entry != "" {
			// A preloaded .venv could bypass the installation check entirely.
			switch {
			case required[item]:
				delete(required, item)
			case path.Dir(item) == "wheels" && strings.HasSuffix(item, ".whl"):
				hasWheel = true
			default:
				return fmt.Errorf("unexpected project file %q", item)
			}
		}
		if err := extractFile(ctx, root, local, f, buf); err != nil {
			return fmt.Errorf("%s: %w", item, err)
		}
		if entry != "" && strings.HasSuffix(item, ".whl") {
			if err := budget.checkWheel(ctx, filepath.Join(dest, local)); err != nil {
				return fmt.Errorf("%s: %w", item, err)
			}
		}
	}
	if entry != "" && (len(required) > 0 || !hasWheel) {
		return errors.New("incomplete project")
	}
	return nil
}

func extractFile(ctx context.Context, root *os.Root, name string, f *zip.File, buf []byte) error {
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|f.Mode()&0100)
	if err != nil {
		return err
	}
	// zip.File.Open enforces the declared uncompressed size and checksum.
	_, err = io.CopyBuffer(cancelWriter{ctx, dst}, src, buf)
	return errors.Join(err, dst.Close())
}

type cancelWriter struct {
	ctx context.Context
	dst io.Writer
}

func (w cancelWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.dst.Write(p)
}
