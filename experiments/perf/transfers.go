package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/bhilton/remote-agent/client"
)

func (e *experiment) measureTransfers(ctx context.Context, a agent) error {
	source := filepath.Join(a.root, "source")
	target := filepath.Join(a.root, "target")
	for _, transfer := range []struct {
		direction string
		mib       int64
	}{{"download", 1024}, {"upload", 1}, {"upload", 256}} {
		name := fmt.Sprintf("%s_%d", transfer.direction, transfer.mib)
		if a.tlsConfig != nil {
			name = "tls_" + name
		}
		download := transfer.direction == "download"
		length := transfer.mib << 20
		digest, err := prepare(source, length)
		if err != nil {
			return err
		}
		if download {
			hash := sha256.New()
			var trace requestTrace
			if _, err := receive(trace.context(ctx), a, source, length, hash); err != nil {
				return err
			}
			if err := trace.checkReuse(); err != nil {
				return err
			}
			if fmt.Sprintf("%x", hash.Sum(nil)) != digest {
				return errors.New("download checksum mismatch")
			}
		}
		const count = 5
		var before counters
		for i := -1; i < count; i++ {
			if i == 0 {
				before, err = readCounters(a.pid)
				if err != nil {
					return err
				}
			}
			var trace requestTrace
			requestCtx := trace.context(ctx)
			var elapsed time.Duration
			if download {
				elapsed, err = receive(requestCtx, a, source, length, io.Discard)
			} else {
				elapsed, err = send(requestCtx, a, source, target, length, digest, i >= 0)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if err := trace.checkReuse(); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if i >= 0 {
				e.Samples[name+"_ms"] = append(e.Samples[name+"_ms"], ms(elapsed))
				e.Samples[name+"_MiB_per_s"] = append(e.Samples[name+"_MiB_per_s"], float64(transfer.mib)/elapsed.Seconds())
			}
		}
		if err := e.recordCPU(a.pid, name, before, count*float64(transfer.mib)/1024); err != nil {
			return err
		}
	}
	return nil
}

func prepare(path string, length int64) (string, error) {
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, err = io.CopyN(io.MultiWriter(f, hash), rand.Reader, length)
	return fmt.Sprintf("%x", hash.Sum(nil)), errors.Join(err, f.Close())
}

func receive(ctx context.Context, a agent, path string, length int64, dst io.Writer) (time.Duration, error) {
	start := time.Now()
	body, err := a.ReadFile(ctx, path, client.ReadFileOptions{})
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(dst, body)
	elapsed := time.Since(start)
	if err = errors.Join(err, body.Close()); err != nil {
		return 0, err
	}
	if n != length {
		return 0, fmt.Errorf("downloaded %d bytes, expected %d", n, length)
	}
	return elapsed, nil
}

func send(ctx context.Context, a agent, source, target string, length int64, digest string, replace bool) (time.Duration, error) {
	f, err := os.Open(source)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	start := time.Now()
	written, created, err := a.WriteFile(ctx, target, io.LimitReader(f, length), client.WriteFileOptions{})
	elapsed := time.Since(start)
	if err != nil {
		return 0, err
	}
	if written.Size != length || written.SHA256 != digest || replace && created {
		return 0, errors.New("upload size, checksum or replacement mismatch")
	}
	return elapsed, nil
}
