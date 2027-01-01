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

func unpack(ctx context.Context, dir, name, entry string) error {
	source, err := zip.OpenReader(filepath.Join(dir, name+".zip"))
	if err != nil {
		return err
	}
	defer source.Close()
	if len(source.File) > maxEntries {
		return errors.New("too many ZIP entries")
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
 var total uint64
	required := map[string]bool{"pyproject.toml": true, "uv.lock": true, entry: true}
	hasWheel := false
	for _, f := range source.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.UncompressedSize64 > maxExpandedBytes-total {
			return errors.New("archive expands beyond limit")
		}
		total += f.UncompressedSize64
		item := strings.TrimSuffix(f.Name, "/")
		local, err := filepath.Localize(item)
		if err != nil || item == "." || strings.ContainsAny(item, `\:`) || f.Mode().Type()&^os.ModeDir != 0 {
			return fmt.Errorf("invalid archive entry %q", f.Name)
		}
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
