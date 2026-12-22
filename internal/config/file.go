package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"unicode/utf8"
)

// fileSettings is the configuration file as written: a nil field is a setting
// the file leaves out.
type fileSettings struct {
	listen      *string
	stateDir    *string
	tls         *tlsFileSettings
	log         *logFileSettings
	bootMode    *string
	processes   *processesFileSettings
	connections *connectionsFileSettings
	developer   *developerFileSettings
	// unknown lists the settings the agent does not know, as dotted paths
	// such as "log.colour".
	unknown []string
}

type tlsFileSettings struct {
	certificate, privateKey, clientCA *string
}

type logFileSettings struct {
	level *string
}

type processesFileSettings struct {
	containment   *string
	maxAgeSeconds *int64
}

type connectionsFileSettings struct {
	idleTimeoutSeconds *int64
}

type developerFileSettings struct {
	allowNonLoopback bool
	bootID           *string
}

// utf8BOM is the byte order mark that some Windows editors and shells put at
// the start of a UTF-8 file.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// parseSettings decodes the content of a configuration file.
func parseSettings(data []byte) (*fileSettings, error) {
	// encoding/json rejects a byte order mark with a message about an
	// invalid character, which does not tell the reader what to fix. The
	// mark carries no information, so it is dropped.
	data = bytes.TrimPrefix(data, utf8BOM)
	// encoding/json replaces invalid UTF-8 without an error. A path that
	// was silently altered would point somewhere else, so it is refused.
	if !utf8.Valid(data) {
		return nil, errors.New("is not valid UTF-8")
	}
	settings := &fileSettings{}
	err := decodeObject(data, "", settings, map[string]fieldDecoder{
		"listen":      func(raw json.RawMessage) error { return decodeValue(raw, &settings.listen, "a string") },
		"state_dir":   func(raw json.RawMessage) error { return decodeValue(raw, &settings.stateDir, "a string") },
		"tls":         func(raw json.RawMessage) error { return parseTLS(raw, settings) },
		"log":         func(raw json.RawMessage) error { return parseLog(raw, settings) },
		"boot_mode":   func(raw json.RawMessage) error { return decodeValue(raw, &settings.bootMode, "a string") },
		"processes":   func(raw json.RawMessage) error { return parseProcesses(raw, settings) },
		"connections": func(raw json.RawMessage) error { return parseConnections(raw, settings) },
		"developer":   func(raw json.RawMessage) error { return parseDeveloper(raw, settings) },
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(settings.unknown)
	return settings, nil
}

func parseTLS(raw json.RawMessage, settings *fileSettings) error {
	settings.tls = &tlsFileSettings{}
	return decodeObject(raw, "tls", settings, map[string]fieldDecoder{
		"certificate": func(raw json.RawMessage) error { return decodeValue(raw, &settings.tls.certificate, "a string") },
		"private_key": func(raw json.RawMessage) error { return decodeValue(raw, &settings.tls.privateKey, "a string") },
		"client_ca":   func(raw json.RawMessage) error { return decodeValue(raw, &settings.tls.clientCA, "a string") },
	})
}

func parseLog(raw json.RawMessage, settings *fileSettings) error {
	settings.log = &logFileSettings{}
	return decodeObject(raw, "log", settings, map[string]fieldDecoder{
		"level": func(raw json.RawMessage) error { return decodeValue(raw, &settings.log.level, "a string") },
	})
}

func parseProcesses(raw json.RawMessage, settings *fileSettings) error {
	settings.processes = &processesFileSettings{}
	return decodeObject(raw, "processes", settings, map[string]fieldDecoder{
		"containment": func(raw json.RawMessage) error { return decodeValue(raw, &settings.processes.containment, "a string") },
		"max_age_seconds": func(raw json.RawMessage) error {
			return decodeValue(raw, &settings.processes.maxAgeSeconds, "a whole number")
		},
	})
}

func parseConnections(raw json.RawMessage, settings *fileSettings) error {
	settings.connections = &connectionsFileSettings{}
	return decodeObject(raw, "connections", settings, map[string]fieldDecoder{
		"idle_timeout_seconds": func(raw json.RawMessage) error {
			return decodeValue(raw, &settings.connections.idleTimeoutSeconds, "a whole number")
		},
	})
}

func parseDeveloper(raw json.RawMessage, settings *fileSettings) error {
	settings.developer = &developerFileSettings{}
	return decodeObject(raw, "developer", settings, map[string]fieldDecoder{
		"allow_non_loopback": func(raw json.RawMessage) error {
			var value *bool
			if err := decodeValue(raw, &value, "true or false"); err != nil {
				return err
			}
			settings.developer.allowNonLoopback = *value
			return nil
		},
		"boot_id": func(raw json.RawMessage) error {
			return decodeValue(raw, &settings.developer.bootID, "a string")
		},
	})
}

// fieldDecoder stores one setting's value.
type fieldDecoder func(raw json.RawMessage) error

// decodeObject decodes the JSON object in data. Each member with a decoder in
// fields is passed to it, and every other member is recorded in
// settings.unknown. prefix is the dotted path of the object itself, empty for
// the top level.
//
// Members are matched by exact name. Decoding into a struct would match names
// without regard to case, and would give no way to tell which members were
// ignored.
func decodeObject(data []byte, prefix string, settings *fileSettings, fields map[string]fieldDecoder) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil || members == nil {
		if prefix == "" {
			return fmt.Errorf("must hold one JSON object: %w", describe(err))
		}
		return errors.New("must be an object")
	}
	for name, raw := range members {
		path := joinPath(prefix, name)
		decode, known := fields[name]
		if !known {
			settings.unknown = append(settings.unknown, path)
			continue
		}
		if err := decode(raw); err != nil {
			return atPath(path, err)
		}
	}
	return nil
}

// settingError is a problem with one setting, named by its dotted path.
type settingError struct {
	path   string
	reason string
}

func (e *settingError) Error() string { return e.path + ": " + e.reason }

// atPath names the setting an error belongs to. An error from a nested object
// already names its own, more exact, setting and is passed through.
func atPath(path string, err error) error {
	if _, ok := errors.AsType[*settingError](err); ok {
		return err
	}
	return &settingError{path: path, reason: err.Error()}
}

// decodeValue decodes one JSON value into *dst. kind describes the expected
// type in the error message, for example "a string".
func decodeValue[T any](raw json.RawMessage, dst **T, kind string) error {
	// Unmarshal would accept null and leave the setting unset. A null is
	// more likely a mistake than a way to ask for the default.
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("must be %s, not null", kind)
	}
	value := new(T)
	if err := json.Unmarshal(raw, value); err != nil {
		return fmt.Errorf("must be %s", kind)
	}
	*dst = value
	return nil
}

// describe turns a decoding failure into text for the top-level message. A nil
// error means the document was the JSON value null.
func describe(err error) error {
	if err == nil {
		return errors.New("found null")
	}
	return err
}

func joinPath(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}
