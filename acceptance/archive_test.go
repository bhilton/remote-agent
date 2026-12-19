package acceptance

import (
	"bytes"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

func TestArchiveSelection(t *testing.T) {
	covers(t, "FILE-3", "FILE-4", "ADR 0032")
	t.Parallel()
	bothModes(t, archiveSelection)
}

func archiveSelection(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	root := buildTree(t, agent)
	writeLocal(t, filepath.Join(root, "logs", "old", "run.log"), "previous")
	writeLocal(t, filepath.Join(root, "upper.LOG"), "upper")
	writeLocal(t, filepath.Join(root, "logs", "debug.dmp"), "dump")
	check := func(t *testing.T, dir string, opts client.ArchiveDirectoryOptions, want map[string]string) {
		t.Helper()
		body, err := agent.Client.ArchiveDirectoryWithOptions(caseContext(t), dir, opts)
		if err != nil {
			t.Fatal(err)
		}
		defer body.Close()
		if got := archiveMembers(t, body); !maps.Equal(got, want) {
			t.Errorf("archive for %+v holds %q, want %q", opts, got, want)
		}
	}

	check(t, root, client.ArchiveDirectoryOptions{
		Include: []string{"logs/**", "**/*.log", "a.txt", "empty/**", "optional.xml"},
		Exclude: []string{"**/*.dmp", "logs/**/[x-z].log"},
	}, map[string]string{
		"a.txt": "aa", "b.log": "b", "empty/": "(directory)", "logs/": "(directory)",
		"logs/run.log": "run", "logs/old/": "(directory)", "logs/old/run.log": "previous",
	})
	check(t, root, client.ArchiveDirectoryOptions{
		Include: []string{"logs", "logs/**/r?n.log"},
	}, map[string]string{"logs/": "(directory)", "logs/run.log": "run", "logs/old/run.log": "previous"})
	check(t, root, client.ArchiveDirectoryOptions{Exclude: []string{"logs", "*.txt"}},
		map[string]string{"b.log": "b", "empty/": "(directory)", "upper.LOG": "upper"})

	// A star must never split the last character and let a negated class
	// exclude a file whose name should survive.
	writeLocal(t, filepath.Join(root, "界.log"), "keep")
	check(t, root, client.ArchiveDirectoryOptions{Include: []string{"*.log"}, Exclude: []string{"*[^界].log"}},
		map[string]string{"界.log": "keep"})

	none := client.ArchiveDirectoryOptions{Include: []string{"missing.xml"}}
	body, err := agent.Client.ArchiveDirectoryWithOptions(caseContext(t), root, none)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	// A tar reader also accepts a zero-byte body as EOF. Require the two
	// terminating blocks so a missing response cannot pass as an empty tar.
	if data, err := io.ReadAll(body); err != nil || !bytes.Equal(data, make([]byte, 1024)) {
		t.Fatalf("empty archive: %d bytes (%v), want two zero blocks", len(data), err)
	}
	_, err = agent.Client.ArchiveDirectoryWithOptions(caseContext(t), filepath.Join(root, "missing"), none)
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")

	t.Run("links", func(t *testing.T) {
		alias := filepath.Join(t.TempDir(), "alias")
		makeLink(t, root, alias)
		makeLink(t, "logs", filepath.Join(root, "child"))
		check(t, alias, client.ArchiveDirectoryOptions{Include: []string{"child/**", "a.txt"}},
			map[string]string{"child": "->logs", "a.txt": "aa"})
	})
}

func TestArchiveSelectionReadFailures(t *testing.T) {
	covers(t, "FILE-3", "FILE-4", "ADR 0032")
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix permission bits and an ordinary account")
	}
	t.Parallel()
	bothModes(t, archiveSelectionReadFailures)
}

func archiveSelectionReadFailures(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	root := t.TempDir()
	// Force the first member onto the wire before the later error.
	writeLocal(t, filepath.Join(root, "a.log"), strings.Repeat("a", 128<<10))
	file := filepath.Join(root, "bad.log")
	writeLocal(t, file, "unreadable")
	dir := filepath.Join(root, "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeLocal(t, filepath.Join(dir, "x.log"), "hidden")
	for _, path := range []string{file, dir} {
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(path, 0700); err != nil {
				t.Error(err)
			}
		})
	}
	for _, tc := range []struct {
		opts     client.ArchiveDirectoryOptions
		complete bool
	}{
		{client.ArchiveDirectoryOptions{Include: []string{"a.log"}}, true},
		{client.ArchiveDirectoryOptions{Exclude: []string{"bad.log", "private"}}, true},
		{client.ArchiveDirectoryOptions{Include: []string{"a.log", "private"}}, true},
		{client.ArchiveDirectoryOptions{Include: []string{"*.log"}}, false},
		{client.ArchiveDirectoryOptions{Include: []string{"a.log", "private/**"}}, false},
	} {
		body, err := agent.Client.ArchiveDirectoryWithOptions(caseContext(t), root, tc.opts)
		if err != nil {
			t.Fatal(err)
		}
		n, err := io.Copy(io.Discard, body)
		body.Close()
		if n == 0 || (err == nil) != tc.complete {
			t.Errorf("archive for %+v: %d bytes (%v), want complete=%v", tc.opts, n, err, tc.complete)
		}
	}
}

func TestArchiveRejectsInvalidPatterns(t *testing.T) {
	covers(t, "FILE-4", "ADR 0032")
	t.Parallel()
	agent := startAgent(t)
	root := t.TempDir()
	// A bad selector must fail before even opening the root.
	_, err := agent.Client.ArchiveDirectoryWithOptions(caseContext(t), filepath.Join(root, "missing"),
		client.ArchiveDirectoryOptions{Include: []string{"never/match/["}})
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	for _, invalid := range []string{"", "/root", "C:/logs", `logs\*.log`, "logs/../file", "a//b", "./x", "logs/", "x\x00y", "a/[bad"} {
		for _, opts := range []client.ArchiveDirectoryOptions{
			{Include: []string{"**", invalid}},
			{Exclude: []string{"**", invalid}},
		} {
			body, err := agent.Client.ArchiveDirectoryWithOptions(caseContext(t), root, opts)
			if err == nil {
				body.Close()
				t.Fatalf("invalid pattern in %+v started a tar response", opts)
			}
			requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
		}
	}
}
