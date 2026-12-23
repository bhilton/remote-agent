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
		"longest deadline":    {Argv: []string{"prog"}, TimeoutSeconds: MaxTimeoutSeconds},
		"no grace period":     {Argv: []string{"prog"}, GraceSeconds: seconds(0)},
		"longest grace":       {Argv: []string{"prog"}, GraceSeconds: seconds(MaxGraceSeconds)},
		"leftovers kept":      {Argv: []string{"prog"}, LeftoverChildren: LeftoverKeep},
		"leftovers stopped":   {Argv: []string{"prog"}, LeftoverChildren: LeftoverStop},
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
		"negative deadline":       {Request{Argv: []string{"prog"}, TimeoutSeconds: -1}, "timeout_seconds"},
		"deadline too long":       {Request{Argv: []string{"prog"}, TimeoutSeconds: MaxTimeoutSeconds + 1}, "timeout_seconds"},
		"negative grace period":   {Request{Argv: []string{"prog"}, GraceSeconds: seconds(-1)}, "grace_seconds"},
		"grace period too long":   {Request{Argv: []string{"prog"}, GraceSeconds: seconds(MaxGraceSeconds + 1)}, "grace_seconds"},
		"unknown leftover policy": {Request{Argv: []string{"prog"}, LeftoverChildren: "kill"}, "leftover_children"},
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
		"later defaults written": {RequestID: "r", Argv: []string{"prog", "a"}, Env: map[string]string{"A": "1", "B": "2", "C": "3"}, Labels: map[string]string{"x": "1", "y": "2"},
			GraceSeconds: seconds(DefaultGraceSeconds), LeftoverChildren: LeftoverStop},
	}
	for name, request := range same {
		if got := normalized(request); got != want {
			t.Errorf("%s: the fingerprint differs for the same request", name)
		}
	}

	different := map[string]func(*Request){
		"instance":  func(r *Request) { r.ExpectedInstanceID = "instance" },
		"argument":  func(r *Request) { r.Argv = []string{"prog", "b"} },
		"split":     func(r *Request) { r.Argv = []string{"prog a"} },
		"script":    func(r *Request) { r.Argv, r.Script = nil, "prog a" },
		"cwd":       func(r *Request) { r.Cwd = absolutePath(t) },
		"variable":  func(r *Request) { r.Env = map[string]string{"A": "1", "B": "2", "C": "4"} },
		"capture":   func(r *Request) { r.Capture.Stderr = CaptureStdout },
		"label":     func(r *Request) { r.Labels = map[string]string{"x": "1"} },
		"no labels": func(r *Request) { r.Labels = nil },
		"deadline":  func(r *Request) { r.TimeoutSeconds = 60 },
		"grace":     func(r *Request) { r.GraceSeconds = seconds(0) },
		"leftovers": func(r *Request) { r.LeftoverChildren = LeftoverKeep },
	}
	for name, change := range different {
		request := Request{RequestID: "r", Argv: []string{"prog", "a"}, Env: map[string]string{"A": "1", "B": "2", "C": "3"}, Labels: map[string]string{"x": "1", "y": "2"}}
		change(&request)
		if got := normalized(request); got == want {
			t.Errorf("%s: the fingerprint is the same for a different request", name)
		}
	}
}

func seconds(n int64) *int64 { return &n }

// A fingerprint is stored in the request record, and a client may repeat a
// request across an update of the agent. A request that uses none of the
// fields added since must therefore keep the fingerprint that the first
// version of the records gave it. This value was computed by that version.
func TestFingerprintOfTheFirstRecordsIsKept(t *testing.T) {
	request := Request{RequestID: "r", Argv: []string{"prog", "a"}, Env: map[string]string{"A": "1", "B": "2"}, Labels: map[string]string{"x": "1"}}
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	const first = "b982a574f2a01557f0521db9ad5dc9ce02fa76f3fbfc7f7866230146bc7863d8"
	if got := request.Fingerprint(); got != first {
		t.Errorf("the fingerprint is %s, want %s as the first records have it", got, first)
	}
}

// Pin the script encoding and the non-default options to the request
// records written by 84bef38 in acceptance/testdata/processes/baseline.
func TestBaselineFingerprints(t *testing.T) {
	for _, tc := range []struct {
		request Request
		want    string
	}{
		{
			Request{RequestID: "fixture-script", Script: "echo fixture"},
			"6caa01f724a092c325cbc8a5bb1ce05270d5ff3ff7157c53e07410098d367b67",
		},
		{
			Request{
				RequestID: "fixture-options", Argv: []string{"testprog", "steps", "err:merged", "exit:0"},
				Env: map[string]string{"FIXTURE": "a&b", "EMPTY": ""}, Labels: map[string]string{"task": "sample", "group": "one"},
				TimeoutSeconds: 60, GraceSeconds: seconds(3), LeftoverChildren: LeftoverKeep,
				Capture: Capture{Stdout: CaptureFile, Stderr: CaptureStdout},
			},
			"b7517935d75e2a69d9c748ae3973f7663eae70ff9f758d0fc742fe965699d2db",
		},
	} {
		if err := tc.request.Normalize(); err != nil {
			t.Fatal(err)
		}
		if got := tc.request.Fingerprint(); got != tc.want {
			t.Errorf("%s fingerprint = %s, want %s", tc.request.RequestID, got, tc.want)
		}
	}
}
