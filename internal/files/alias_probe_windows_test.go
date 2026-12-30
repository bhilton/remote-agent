package files

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadAliases(t *testing.T) {
	aliases := 0
	for _, dst := range []string{"0-UPLO~1", "1-UPLO~1", "0-UPLO~1.UPL", "1-UPLO~1.UPL", ".0-UPLOAD-123456", ".1-upload-123456", "data.bin"} {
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
	t.Logf("distinct short aliases observed: %d of 84", aliases)
}
