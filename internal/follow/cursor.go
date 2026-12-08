package follow

import (
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/bhilton/remote-agent/internal/files"
)

const (
	// cursorVersion is the format of the cursor. A cursor of another
	// version is refused, and the client starts again without one.
	cursorVersion = 1
	// maxCursorBytes bounds what a cursor may unpack to, so that a client
	// cannot make the agent unpack without end.
	maxCursorBytes = 4 << 20
	// prefixLength is how many bytes from the start of a file a cursor
	// keeps a checksum of.
	prefixLength = 256
)

// ErrCursor means a cursor is not one that a Follower made.
var ErrCursor = errors.New("the cursor is not valid")

// position is where delivery of one file stands. A cursor is a list of
// them.
type position struct {
	// Path is the name the file is followed under.
	Path string `json:"p"`
	// Identity is the identity of the file, as files.Identity writes it.
	Identity string `json:"i"`
	// Offset is the number of bytes delivered.
	Offset int64 `json:"o"`
	// PrefixLength and Prefix are a checksum of the first bytes of the
	// file, as many as were delivered and at most prefixLength.
	//
	// The identity alone does not prove that a file found later is the one
	// the cursor means: an operating system may give the inode number of a
	// removed file to a new one, and a file can be emptied and written
	// again. Going on at the offset in such a file would leave out its
	// start without a word. A log is only ever appended to, so the same
	// file still starts with the same bytes.
	PrefixLength int64  `json:"n,omitempty"`
	Prefix       string `json:"h,omitempty"`
	// Tail is a checksum of the last bytes delivered before Offset, as
	// many as were delivered and at most trailLength. It is empty when the
	// Follower did not hold all of them.
	//
	// The start says little about the rest of a file: many logs begin with
	// the same banner or header each time they are written, so a file that
	// was emptied and written again can start as the old one did. A file
	// that was only appended to still holds, just before the offset, the
	// bytes that were delivered there.
	//
	// A cursor of an agent that did not write this field is still good:
	// the file is then told by its identity and its start.
	Tail string `json:"t,omitempty"`
}

type cursorContent struct {
	Version int        `json:"v"`
	Files   []position `json:"f"`
}

// encodeCursor packs positions into the text a client keeps. It is packed
// because paths are long and alike, and the text travels in a URL.
func encodeCursor(positions []position) string {
	var packed bytes.Buffer
	// Neither the level nor a write to memory can fail.
	packer, _ := flate.NewWriter(&packed, flate.BestSpeed)
	_ = json.NewEncoder(packer).Encode(cursorContent{Version: cursorVersion, Files: positions})
	_ = packer.Close()
	return base64.RawURLEncoding.EncodeToString(packed.Bytes())
}

// decodeCursor unpacks what encodeCursor made. Every other text is refused
// with ErrCursor.
func decodeCursor(text string) ([]position, error) {
	packed, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCursor, err)
	}
	unpacked, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(packed)), maxCursorBytes+1))
	if err != nil || len(unpacked) > maxCursorBytes {
		return nil, fmt.Errorf("%w: it cannot be unpacked", ErrCursor)
	}
	var content cursorContent
	if err := json.Unmarshal(unpacked, &content); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCursor, err)
	}
	if content.Version != cursorVersion {
		return nil, fmt.Errorf("%w: it has version %d, and this agent reads version %d", ErrCursor, content.Version, cursorVersion)
	}
	for _, p := range content.Files {
		if err := p.check(); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrCursor, err)
		}
	}
	return content.Files, nil
}

func (p position) check() error {
	if clean, err := files.CleanPath(p.Path); err != nil || clean != p.Path {
		return fmt.Errorf("the path %q is not a clean absolute path", p.Path)
	}
	if _, err := files.ParseIdentity(p.Identity); err != nil {
		return err
	}
	if p.Offset < 0 || p.PrefixLength < 0 || p.PrefixLength > prefixLength || p.PrefixLength > p.Offset {
		return fmt.Errorf("the offsets of %q are out of range", p.Path)
	}
	return nil
}

// prefixOf returns the checksum of the first length bytes of the file.
func prefixOf(file *os.File, length int64) (string, error) {
	start := make([]byte, length)
	if _, err := file.ReadAt(start, 0); err != nil {
		return "", err
	}
	return checksum(start), nil
}

// checksum returns the checksum of bytes that a cursor keeps.
func checksum(content []byte) string {
	sum := sha256.Sum256(content)
	// Eight bytes tell two logs apart well enough and keep the cursor
	// short.
	return hex.EncodeToString(sum[:8])
}
