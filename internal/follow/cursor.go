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

	"github.com/bhilton/remote-agent/internal/files"
)

const (
	// cursorVersion is the format of the cursor. A cursor of another
	// version is refused, and the client starts again without one.
	cursorVersion = 1
	// maxCursorBytes bounds what a cursor may unpack to, so that a client
	// cannot make the agent unpack without end.
	maxCursorBytes = 4 << 20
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
	// Tail checks up to trailLength bytes just before Offset. A log
	// rewritten with the same header may differ only near the end.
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
	if len(content.Files) > MaxFiles {
		return nil, fmt.Errorf("%w: more than %d file positions", ErrCursor, MaxFiles)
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
	if p.Offset < 0 {
		return fmt.Errorf("the offset of %q is negative", p.Path)
	}
	if p.Offset > 0 && p.Tail == "" {
		return fmt.Errorf("the checksum of %q is missing", p.Path)
	}
	return nil
}

// checksum returns the checksum of bytes that a cursor keeps.
func checksum(content []byte) string {
	sum := sha256.Sum256(content)
	// Eight bytes tell two logs apart well enough and keep the cursor
	// short.
	return hex.EncodeToString(sum[:8])
}
