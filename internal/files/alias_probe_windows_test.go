package files

import (
	"golang.org/x/sys/windows"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadAliases(t *testing.T) {
	aliases := 0
	for _, dst := range []string{"0-UPLO~1", "1-UPLO~1", "0-UPLO~1.UPL", "1-UPLO~1.UPL", ".0-UPLOAD-123456", ".1-upload-123456", "data.bin", "0ABCDEFG.UPL", "1abcdefg.upl"} {
		root := t.TempDir()
		if _, err := os.Stat(filepath.Join(root, dst)); !os.IsNotExist(err) {
			t.Fatal("name already present before first stage", dst, err)
		}
		for i := 0; i < 12; i++ {
			p, _, err := writePartial(filepath.Join(root, dst), strings.NewReader("probe"), 0600, nil)
			if err != nil {
				t.Fatal(err)
			}
			name, err := windows.UTF16PtrFromString(p)
			if err != nil {
				t.Fatal(err)
			}
			var b [1024]uint16
			n, err := windows.GetShortPathName(name, &b[0], uint32(len(b)))
			if err != nil || n == 0 || int(n) >= len(b) {
				t.Fatal(n, err)
			}
			short := filepath.Base(windows.UTF16ToString(b[:n]))
			if short != filepath.Base(p) {
				t.Errorf("alias %q for %q", short, p)
				aliases++
			}
			if i == 0 || i == 11 {
				t.Logf("requested=%q staged=%q short=%q", dst, filepath.Base(p), short)
			}
			if _, err := os.Stat(filepath.Join(root, dst)); !os.IsNotExist(err) {
				t.Fatalf("destination already visible %s %v", dst, err)
			}
		}
	}
	t.Logf("distinct short aliases observed: %d of 108", aliases)
}

type probeLinkReader struct {
	t     *testing.T
	path  string
	first bool
}

func (r *probeLinkReader) Read(p []byte) (int, error) {
	if !r.first {
		r.first = true
		return copy(p, "first"), nil
	}
	data, err := os.ReadFile(r.path)
	r.t.Logf("during upload: read=%q absent=%t err=%T", string(data), os.IsNotExist(err), err)
	if !os.IsNotExist(err) {
		r.t.Fatal(err)
	}
	return 0, io.EOF
}
func TestLinkAliasObservation(t *testing.T) {
	for _, target := range []string{"0-UPLO~1", "1-UPLO~1", "missing.conf", "0ABCDEFG.UPL", "1ABCDEFG.UPL"} {
		t.Run(target, func(t *testing.T) {
			link := filepath.Join(t.TempDir(), "app.conf")
			if strings.HasSuffix(target, ".UPL") {
				if err := os.Symlink(target, filepath.Join(filepath.Dir(link), "middle")); err != nil {
					t.Fatal(err)
				}
				target = "middle"
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(link); !os.IsNotExist(err) {
				t.Fatal("not initially dangling", err)
			}
			if _, err := Write(link, &probeLinkReader{t: t, path: link}, WriteOptions{}); err != nil {
				t.Fatal(err)
			}
			requireRegular(t, link)
			requireContent(t, link, "first")
		})
	}
}
