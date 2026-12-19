package files

import "testing"

func TestArchiveSelection(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		include, exclude []string
		name             string
		emit, descend    bool
	}{
		{nil, nil, "logs", true, true},
		{nil, []string{"logs"}, "logs", false, false},
		{[]string{"logs/**"}, []string{"**/old"}, "logs/old", false, false},
		{[]string{"logs"}, nil, "logs", true, false},
		{[]string{"logs/**"}, nil, "logs", true, true},
		{[]string{"logs/**"}, nil, "Logs", false, false},
		{[]string{"logs", "logs/*"}, nil, "logs", true, true},
		{[]string{"logs/*"}, nil, "logs", false, true},
		{[]string{"logs/*"}, nil, "logs/old/app", false, false},
		{[]string{"**/**"}, nil, "logs/old", true, true},
		{[]string{"**/logs/**"}, nil, "a/logs/b/logs/c", true, true},
		{[]string{"**/logs/**"}, nil, "other", false, true},
		{[]string{"**/logs/logs/end"}, nil, "logs/logs/logs/end", true, true},
		{[]string{"**/*.log"}, nil, "run.log", true, true},
		{[]string{"a/**/b/**/c"}, nil, "a/b/c", true, true},
		{[]string{"a/**/b/**/c"}, nil, "a/x/b/y/c", true, true},
		{[]string{"**.log"}, nil, "a/run.log", false, false},
		{[]string{"[a-z]?"}, nil, "aé", true, false},
		{[]string{"*[^é].log"}, nil, "é.log", false, false},
		{nil, []string{"*[^é].log"}, "海é.log", true, true},
		{[]string{"*[^é].log"}, nil, "é海.log", true, false},
		{[]string{"*??"}, nil, "海", false, false},
		{[]string{"***??"}, nil, "é海", true, false},
		{[]string{"*[*]?"}, nil, "海*é", true, false},
		{[]string{"*[*]?"}, nil, "海é", false, false},
		{[]string{"*é*?[海]"}, nil, "éaé海", true, false},
		{[]string{"*é*?[海]"}, nil, "é海", false, false},
	} {
		a, err := OpenArchive(root, ArchiveOptions{Include: tc.include, Exclude: tc.exclude})
		if err != nil {
			t.Fatal(err)
		}
		if emit, descend := a.selectEntry(tc.name); emit != tc.emit || descend != tc.descend {
			t.Errorf("include %q exclude %q name %q: emit=%v descend=%v, want %v %v", tc.include, tc.exclude, tc.name, emit, descend, tc.emit, tc.descend)
		}
	}
}

func TestArchiveInvalidPatternBeforeMissingRoot(t *testing.T) {
	for _, pattern := range []string{"z:relative", "A:", "missing/**/foo*[", "a/./b", "a/..", "a\\b"} {
		_, err := OpenArchive("", ArchiveOptions{Exclude: []string{"**", pattern}})
		if KindOf(err) != KindInvalid {
			t.Errorf("%q: got %v, want invalid pattern", pattern, err)
		}
	}
}
