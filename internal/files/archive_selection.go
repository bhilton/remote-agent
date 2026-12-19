package files

import (
	"path"
	"strings"
	"unicode/utf8"
)

// ArchiveOptions selects relative, slash-separated archive names.
// An empty Include selects everything. Exclusions prune entire subtrees.
type ArchiveOptions struct {
	Include []string
	Exclude []string
}

type archivePattern []string

func archivePatterns(patterns []string) ([]archivePattern, error) {
	var result []archivePattern
	for _, pattern := range patterns {
		// Native volume rules differ, but selectors have one syntax on all targets.
		drive := len(pattern) >= 2 && pattern[1] == ':' &&
			('a' <= pattern[0] && pattern[0] <= 'z' || 'A' <= pattern[0] && pattern[0] <= 'Z')
		if drive || strings.ContainsAny(pattern, "\\\x00") {
			return nil, Invalid("invalid archive pattern %q", pattern)
		}
		parts := strings.Split(pattern, "/")
		for _, part := range parts {
			if _, err := path.Match(part, ""); err != nil || part == "" || part == "." || part == ".." {
				return nil, Invalid("invalid archive pattern %q", pattern)
			}
		}
		result = append(result, parts)
	}
	return result, nil
}

func (a *Archive) selectEntry(name string) (emit, descend bool) {
	if len(a.include) == 0 && len(a.exclude) == 0 {
		return true, true
	}
	parts := strings.Split(name, "/")
	for _, pattern := range a.exclude {
		if matched, _ := pattern.match(parts); matched {
			return false, false
		}
	}
	if len(a.include) == 0 {
		return true, true
	}
	for _, pattern := range a.include {
		matched, below := pattern.match(parts)
		emit = emit || matched
		descend = descend || below
		if emit && descend {
			break
		}
	}
	return emit, descend
}

// match reports whether the name matches and whether a descendant could
// match. Once reached, ** can absorb any remaining components, so only
// the most recent ** needs to be retried when a suffix fails.
func (p archivePattern) match(name []string) (matched, below bool) {
	i, j := 0, 0
	star, consumed := -1, 0
	for j < len(name) {
		if i < len(p) {
			if p[i] == "**" {
				star, consumed = i, j
				i++
				continue
			}
			if matchComponent(p[i], name[j]) {
				i++
				j++
				continue
			}
		}
		if star == -1 {
			return false, false
		}
		consumed++
		i, j = star+1, consumed
	}
	below = star != -1 || i < len(p)
	for i < len(p) && p[i] == "**" {
		i++
	}
	return i == len(p), below
}

// path.Match retries a star one byte at a time. A following ? or class
// can then mistake a UTF-8 continuation byte for another character.
// Retry only at rune boundaries, keeping the suffix after the last star.
func matchComponent(pattern, name string) bool {
	if !strings.Contains(pattern, "*") || !strings.ContainsAny(pattern, "?[") {
		ok, _ := path.Match(pattern, name)
		return ok
	}
	var suffix, retry string
	for name != "" {
		if strings.HasPrefix(pattern, "*") {
			pattern = pattern[1:]
			suffix, retry = pattern, name
			continue
		}
		_, size := utf8.DecodeRuneInString(name)
		if pattern != "" {
			_, end := utf8.DecodeRuneInString(pattern)
			if pattern[0] == '[' {
				// Classes were validated and backslash escapes are forbidden.
				end = strings.IndexByte(pattern, ']') + 1
			}
			if ok, _ := path.Match(pattern[:end], name[:size]); ok {
				pattern, name = pattern[end:], name[size:]
				continue
			}
		}
		if retry == "" {
			return false
		}
		_, advance := utf8.DecodeRuneInString(retry)
		retry = retry[advance:]
		pattern, name = suffix, retry
	}
	return strings.TrimLeft(pattern, "*") == ""
}
