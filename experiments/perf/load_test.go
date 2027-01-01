package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bhilton/remote-agent/client"
	"github.com/bhilton/remote-agent/internal/fileio"
	"github.com/bhilton/remote-agent/internal/state"
)

// beginLoad keeps pressure off the agent's own files while using the same volume.
func beginLoad(ctx context.Context, a agent, dir string, blocked bool) (func() (int64, error), error) {
	release := func() error { return nil }
	if blocked {
		var err error
		release, err = stallUpload(ctx, a, filepath.Join(dir, "upload"))
		if err != nil {
			return nil, err
		}
	}
	writers, stop := context.WithCancel(ctx)
	var count [8]atomic.Int64
	var failures [len(count)]error
	var group sync.WaitGroup
	ready := make(chan struct{}, len(count))
	for i := range count {
		group.Go(func() {
			path := filepath.Join(dir, fmt.Sprintf("writer-%d", i))
			data := bytes.Repeat([]byte{byte(i + 1)}, 4096)
			for writers.Err() == nil {
				if err := state.WriteFileDurable(path, data); err != nil {
					failures[i] = err
					stop()
					return
				}
				if count[i].Add(1) == 1 {
					ready <- struct{}{}
				}
			}
		})
	}
	cleanup := func() error {
		stop()
		group.Wait()
		return errors.Join(ctx.Err(), errors.Join(failures[:]...), release())
	}
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for range count {
		select {
		case <-ready:
		case <-writers.Done():
			return nil, cleanup()
		case <-timer.C:
			return nil, errors.Join(errors.New("writer setup timeout"), cleanup())
		}
	}
	var start [len(count)]int64
	for i := range count {
		start[i] = count[i].Load()
	}
	return func() (int64, error) {
		var total int64
		var err error
		for i := range count {
			n := count[i].Load() - start[i]
			if n == 0 {
				err = fmt.Errorf("writer %d made no progress", i)
			}
			total += n
		}
		return total, errors.Join(err, cleanup())
	}, nil
}

// stallUpload withholds EOF after the server has written the payload to its temporary file.
func stallUpload(parent context.Context, a agent, dir string) (func() error, error) {
	c, err := a.freshClient()
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "payload")
	data := bytes.Repeat([]byte("x"), 64<<10)
	ctx, cancel := context.WithCancel(parent)
	r, w := io.Pipe()
	// The transport cannot interrupt a pending read through io.MultiReader.
	context.AfterFunc(ctx, func() { _ = w.CloseWithError(ctx.Err()) })
	done := make(chan error, 1)
	go func() {
		written, created, err := c.WriteFile(ctx, path, io.MultiReader(bytes.NewReader(data), r), client.WriteFileOptions{})
		if err == nil && (!created || written.Path != path || written.Size != int64(len(data)) || written.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data))) {
			err = errors.New("incorrect upload reply")
		}
		done <- err
	}()
	pending := func() (bool, error) {
		files, err := os.ReadDir(dir)
		if err != nil || len(files) == 0 {
			return false, err
		}
		if len(files) != 1 || files[0].Name() == "payload" {
			return false, errors.New("unexpected upload directory contents before EOF")
		}
		// Directory entry sizes may lag the writer on Windows.
		f, err := fileio.Open(filepath.Join(dir, files[0].Name()))
		if err != nil {
			return false, err
		}
		defer f.Close()
		info, err := f.Stat()
		return err == nil && info.Size() == int64(len(data)), err
	}
	setup, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	for {
		ok, err := pending()
		if err != nil {
			cancel()
			return nil, errors.Join(err, <-done)
		}
		if ok {
			break
		}
		select {
		case err := <-done:
			cancel()
			return nil, errors.Join(errors.New("upload ended before staging"), err)
		case <-setup.Done():
			cancel()
			return nil, errors.Join(setup.Err(), <-done)
		case <-time.After(10 * time.Millisecond):
		}
	}
	return func() error {
		defer cancel()
		ok, err := pending()
		if err != nil || !ok {
			cancel()
			return errors.Join(errors.New("upload no longer staged"), err, <-done)
		}
		select {
		case err := <-done:
			return errors.Join(errors.New("upload finished before release"), err)
		default:
		}
		timer := time.AfterFunc(30*time.Second, cancel)
		defer timer.Stop()
		_ = w.Close()
		if err := <-done; err != nil {
			return err
		}
		got, err := fileio.ReadFile(path)
		if err != nil || !bytes.Equal(got, data) {
			return errors.Join(errors.New("incorrect upload bytes"), err)
		}
		files, err := os.ReadDir(dir)
		if err != nil || len(files) != 1 {
			return errors.Join(errors.New("upload left temporary files"), err)
		}
		return nil
	}, nil
}
