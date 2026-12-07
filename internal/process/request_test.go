package process

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// absolutePath is an absolute path on the system the tests run on.
func absolutePath(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs("work")
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNormalizeFillsInDefaults(t *testing.T) {
	request := Request{Argv: []string{"prog"}}
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	if want := (Capture{Stdout: CaptureFile, Stderr: CaptureFile}); request.Capture != want {
		t.Errorf("capture = %+v, want %+v", request.Capture, want)
	}
}

func TestNormalizeAcceptsValidRequests(t *testing.T) {
	cases := map[string]Request{
		"argument list":       {Argv: []string{"prog", "", "a b", "ünïcode"}},
		"script":              {Script: "echo one\necho two\n"},
		"everything":          {RequestID: strings.Repeat("r", 128), Argv: []string{"prog"}, Cwd: absolutePath(t), Env: map[string]string{"A": "", "B": "x=y"}, Labels: map[string]string{"task": "a=b"}},
		"both streams in one": {Argv: []string{"prog"}, Capture: Capture{Stdout: CaptureFile, Stderr: CaptureStdout}},
		"nothing captured":    {Argv: []string{"prog"}, Capture: Capture{Stdout: CaptureDiscard, Stderr: CaptureDiscard}},
	}
	for name, request := range cases {
		if err := request.Normalize(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNormalizeRefusesInvalidRequests(t *testing.T) {
	cases := map[string]struct {
		request Request
		field   string
	}{
		"no command":              {Request{}, "argv"},
		"empty argument list":     {Request{Argv: []string{}}, "argv"},
		"both forms":              {Request{Argv: []string{"prog"}, Script: "echo"}, "argv"},
		"empty program":           {Request{Argv: []string{"", "x"}}, "argv"},
		"zero byte in argument":   {Request{Argv: []string{"prog", "a\x00b"}}, "argv"},
		"zero byte in script":     {Request{Script: "echo\x00"}, "script"},
		"request ID too long":     {Request{RequestID: strings.Repeat("r", 129), Argv: []string{"prog"}}, "request_id"},
		"relative cwd":            {Request{Argv: []string{"prog"}, Cwd: "work"}, "cwd"},
		"empty variable name":     {Request{Argv: []string{"prog"}, Env: map[string]string{"": "x"}}, "env"},
		"equals in variable name": {Request{Argv: []string{"prog"}, Env: map[string]string{"A=B": "x"}}, "env"},
		"zero byte in variable":   {Request{Argv: []string{"prog"}, Env: map[string]string{"A": "\x00"}}, "env"},
		"unknown stdout capture":  {Request{Argv: []string{"prog"}, Capture: Capture{Stdout: "pipe"}}, "capture.stdout"},
		"stdout to stdout":        {Request{Argv: []string{"prog"}, Capture: Capture{Stdout: CaptureStdout}}, "capture.stdout"},
		"unknown stderr capture":  {Request{Argv: []string{"prog"}, Capture: Capture{Stderr: "pipe"}}, "capture.stderr"},
		"empty label name":        {Request{Argv: []string{"prog"}, Labels: map[string]string{"": "x"}}, "labels"},
		"equals in label name":    {Request{Argv: []string{"prog"}, Labels: map[string]string{"a=b": "x"}}, "labels"},
	}
	for name, tc := range cases {
		err := tc.request.Normalize()
		var invalid *InvalidError
		if !errors.As(err, &invalid) {
			t.Errorf("%s: error = %v, want an *InvalidError", name, err)
			continue
		}
		if invalid.Field != tc.field {
			t.Errorf("%s: the error names the field %q, want %q (%v)", name, invalid.Field, tc.field, err)
		}
	}
}

// The fingerprint decides whether a repeated request ID stands for the same
// request. It must not depend on the order a map happens to be walked in or
// on whether a default was written out, and it must change with anything
// that changes what runs.
func TestFingerprint(t *testing.T) {
	normalized := func(request Request) string {
		t.Helper()
		if err := request.Normalize(); err != nil {
			t.Fatal(err)
		}
		return request.Fingerprint()
	}
	base := Request{RequestID: "r", Argv: []string{"prog", "a"}, Env: map[string]string{"A": "1", "B": "2", "C": "3"}, Labels: map[string]string{"x": "1", "y": "2"}}
	want := normalized(base)

	same := map[string]Request{
		"again":            {RequestID: "r", Argv: []string{"prog", "a"}, Env: map[string]string{"C": "3", "B": "2", "A": "1"}, Labels: map[string]string{"y": "2", "x": "1"}},
		"defaults written": {RequestID: "r", Argv: []string{"prog", "a"}, Env: map[string]string{"A": "1", "B": "2", "C": "3"}, Labels: map[string]string{"x": "1", "y": "2"}, Capture: Capture{Stdout: CaptureFile, Stderr: CaptureFile}},
	}
	for name, request := range same {
		if got := normalized(request); got != want {
			t.Errorf("%s: the fingerprint differs for the same request", name)
		}
	}

	different := map[string]func(*Request){
		"argument":  func(r *Request) { r.Argv = []string{"prog", "b"} },
		"split":     func(r *Request) { r.Argv = []string{"prog a"} },
		"script":    func(r *Request) { r.Argv, r.Script = nil, "prog a" },
		"cwd":       func(r *Request) { r.Cwd = absolutePath(t) },
		"variable":  func(r *Request) { r.Env = map[string]string{"A": "1", "B": "2", "C": "4"} },
		"capture":   func(r *Request) { r.Capture.Stderr = CaptureStdout },
		"label":     func(r *Request) { r.Labels = map[string]string{"x": "1"} },
		"no labels": func(r *Request) { r.Labels = nil },
	}
	for name, change := range different {
		request := Request{RequestID: "r", Argv: []string{"prog", "a"}, Env: map[string]string{"A": "1", "B": "2", "C": "3"}, Labels: map[string]string{"x": "1", "y": "2"}}
		change(&request)
		if got := normalized(request); got == want {
			t.Errorf("%s: the fingerprint is the same for a different request", name)
		}
	}
}
