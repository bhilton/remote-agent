package process

import (
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/bhilton/remote-agent/internal/fileio"
)

// ReadRequest reads request.json. A non-nil record returned with an error
// supplies only the verified request ID and, when valid, its fingerprint.
// ErrNotFound means the directory itself is gone.
func (d Dir) ReadRequest() (*RequestRecord, error) {
	path := d.requestFile()
	data, err := fileio.ReadFile(path)
	if err != nil {
		return nil, d.recordError(err)
	}
	// A missing or null ID cannot stand for an explicitly anonymous request.
	// Decode strictly to reject duplicate names and invalid UTF-8.
	var wire struct {
		RequestRecord
		RequestID *string `json:"request_id"`
		// Unusable attribution must not hide a process or free its request ID.
		RunnerVersion jsontext.Value `json:"runner_version"`
	}
	if json.Unmarshal(data, &wire) != nil {
		// A type error can stop decoding before the identity fields. Retry just
		// those fields from the same snapshot. Never log request contents.
		var identity struct {
			Format      int            `json:"format"`
			ID          string         `json:"id"`
			RequestID   *string        `json:"request_id"`
			Fingerprint jsontext.Value `json:"fingerprint"`
		}
		if json.Unmarshal(data, &identity) != nil {
			return nil, fmt.Errorf("%s: invalid request record", path)
		}
		wire.RequestRecord = RequestRecord{Format: identity.Format, ID: identity.ID}
		wire.RequestID = identity.RequestID
		if json.Unmarshal(identity.Fingerprint, &wire.Fingerprint) != nil {
			wire.Fingerprint = ""
		}
		err = fmt.Errorf("%s: invalid request details", path)
	} else if json.Unmarshal(wire.RunnerVersion, &wire.RequestRecord.RunnerVersion) != nil {
		wire.RequestRecord.RunnerVersion = ""
	}
	if wire.Format != formatVersion {
		return nil, fmt.Errorf("%s: record format %d is not supported", path, wire.Format)
	}
	if !ValidID(wire.ID) || wire.ID != filepath.Base(string(d)) {
		return nil, fmt.Errorf("%s: invalid process ID", path)
	}
	if wire.RequestID == nil || len(*wire.RequestID) > maxRequestIDLength {
		return nil, fmt.Errorf("%s: invalid request_id", path)
	}
	wire.RequestRecord.RequestID = *wire.RequestID
	if len(wire.Fingerprint) != sha256.Size*2 || strings.Trim(wire.Fingerprint, "0123456789abcdef") != "" {
		return &RequestRecord{ID: wire.ID, RequestID: *wire.RequestID}, fmt.Errorf("%s: invalid fingerprint", path)
	}
	return &wire.RequestRecord, err
}
