package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestFixtures(t *testing.T) {
	for _, name := range []string{"success", "timeout"} {
		t.Run(name, func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join("..", "testdata", name+".jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			now := func() time.Time { return time.Time{} }
			if name == "timeout" {
				clock := time.Time{}
				now = func() time.Time { clock = clock.Add(time.Second); return clock }
			}
			code, err := execute(workload{"fixture", 3, 1}, t.TempDir(), &out, now)
			if (name == "success" && (code != 0 || err != nil)) || (name == "timeout" && code != 1) {
				t.Fatalf("exit %d: %v", code, err)
			}
			// A Windows checkout can have CRLF. The writer must always emit LF.
			if !bytes.Equal(out.Bytes(), bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))) {
				t.Fatalf("unexpected events:\n%s", &out)
			}
		})
	}
}

func TestInvalidInputAndReuse(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "workload.json")
	output := filepath.Join(dir, "output")
	args := []string{"--workload", path, "--output-dir", output}
	const valid = `{"attempt_id":"A-1_b","bytes_to_write":3,"operation_timeout_seconds":1}`
	atLimit := valid + strings.Repeat(" ", (1<<20)-len(valid))
	for _, input := range []string{
		atLimit + " ",
		valid + "{}",
		strings.Replace(valid, "A-1_b", "é", 1),
		strings.Replace(valid, "A-1_b", strings.Repeat("a", 65), 1),
		strings.Replace(valid, "3", "8388609", 1),
		strings.Replace(valid, "3", "0", 1),
		strings.Replace(valid, "3", "3.0", 1),
		strings.Replace(valid, ":1", ":301", 1),
		strings.Replace(valid, ":1", ":0", 1),
		strings.Replace(valid, "attempt_id", "ATTEMPT_ID", 1),
		`{"attempt_id":"duplicate",` + valid[1:],
		`{"extra":1,` + valid[1:],
	} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if code, _ := run(args); code != 2 {
			t.Fatalf("%.90q (%d bytes): exit %d", input, len(input), code)
		}
		if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("invalid input claimed output")
		}
	}
	if err := os.WriteFile(path, []byte(atLimit), 0600); err != nil {
		t.Fatal(err)
	}
	if code, err := run(args); code != 0 {
		t.Fatal(code, err)
	}
	if code, _ := run(args); code != 2 {
		t.Fatalf("reused attempt: exit %d", code)
	}
}

func TestWriteFailure(t *testing.T) {
	var out bytes.Buffer
	code, err := execute(workload{"test", 3, 1}, filepath.Join(t.TempDir(), "missing"), &out, time.Now)
	if code != 1 || err == nil || strings.Count(out.String(), `"status":"failed"`) != 2 {
		t.Fatalf("exit %d: %v\n%s", code, err, &out)
	}
}

func TestEventFailure(t *testing.T) {
	code, err := execute(workload{"test", 3, 1}, t.TempDir(), brokenWriter{}, time.Now)
	if code != 2 || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(code, err)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestVerify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.bin")
	for _, data := range []string{"\x00\x01", "\x00\x01\x02\x03", "bad"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := verify(path, 3, func() bool { return false }); err == nil {
			t.Fatalf("accepted %q", data)
		}
	}
}

func TestPacedTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		code, err := execute(workload{"test", 8 * chunkSize, 1}, t.TempDir(), &out, time.Now)
		if code != 1 || !errors.Is(err, os.ErrDeadlineExceeded) || strings.Count(out.String(), `"type":"progress"`) != 5 || strings.Count(out.String(), `"status":"timed_out"`) != 2 {
			t.Fatalf("exit %d: %v\n%s", code, err, &out)
		}
	})
}

func TestDeadlineAfterLastChunk(t *testing.T) {
	var out bytes.Buffer
	now := func() time.Time {
		if strings.Contains(out.String(), `"type":"progress"`) {
			return time.Time{}.Add(time.Second)
		}
		return time.Time{}
	}
	code, err := execute(workload{"test", 3, 1}, t.TempDir(), &out, now)
	if code != 1 || !errors.Is(err, os.ErrDeadlineExceeded) || strings.Contains(out.String(), "verify") {
		t.Fatalf("exit %d: %v\n%s", code, err, &out)
	}
}
