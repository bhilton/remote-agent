package process

import "testing"

func TestScriptFile(t *testing.T) {
	cases := map[string]struct {
		goos, text  string
		name, bytes string
	}{
		"unix keeps the text":            {"linux", "echo a\necho b\r\n", "script.sh", "echo a\necho b\r\n"},
		"macos keeps the text":           {"darwin", "echo ü\n", "script.sh", "echo ü\n"},
		"windows gets its line ends":     {"windows", "echo a\necho b\n", "script.bat", "echo a\r\necho b\r\n"},
		"windows line ends stay":         {"windows", "echo a\r\necho b\r\n", "script.bat", "echo a\r\necho b\r\n"},
		"windows mixed line ends":        {"windows", "a\r\nb\nc", "script.bat", "a\r\nb\r\nc"},
		"windows text is UTF-8, no mark": {"windows", "echo grüße 日本", "script.bat", "echo grüße 日本"},
		"windows lone carriage return":   {"windows", "a\rb\n", "script.bat", "a\rb\r\n"},
	}
	for name, tc := range cases {
		gotName, gotBytes := scriptFile(tc.goos, tc.text)
		if gotName != tc.name || string(gotBytes) != tc.bytes {
			t.Errorf("%s: got %s with %q, want %s with %q", name, gotName, gotBytes, tc.name, tc.bytes)
		}
	}
}
