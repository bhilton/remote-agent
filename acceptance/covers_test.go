package acceptance

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// The bundle sets this to the executable directory before running cases.
var contractRoot = ".."

var (
	// requirementID matches an ID such as "SEC-8" as docs/design.md defines
	// it: in bold at the start of its requirement.
	requirementID = regexp.MustCompile(`\*\*([A-Z]+-[0-9]+)\*\*`)
	// decisionRecord matches a reference such as "ADR 0022".
	decisionRecord = regexp.MustCompile(`^ADR ([0-9]{4})$`)
)

// requirements returns the requirement IDs that docs/design.md defines.
var requirements = sync.OnceValues(func() (map[string]bool, error) {
	design, err := os.ReadFile(filepath.Join(contractRoot, "docs", "design.md"))
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, match := range requirementID.FindAllSubmatch(design, -1) {
		ids[string(match[1])] = true
	}
	return ids, nil
})

// Match only the relative name. The unpacked directory can itself contain
// pattern characters such as brackets.
func hasDecisionRecord(number string) bool {
	found, _ := fs.Glob(os.DirFS(contractRoot), "docs/adr/"+number+"-*.md")
	return len(found) == 1
}

// covers records what a case checks: requirement IDs from docs/design.md,
// such as "SEC-8", and decision records, such as "ADR 0022", for a contract
// that no requirement states. It fails the case when a reference names
// nothing, so that a mistyped or retired ID does not go unnoticed.
func covers(t *testing.T, references ...string) {
	t.Helper()
	known, err := requirements()
	if err != nil {
		t.Fatalf("reading the requirements: %v", err)
	}
	for _, reference := range references {
		if record := decisionRecord.FindStringSubmatch(reference); record != nil {
			if !hasDecisionRecord(record[1]) {
				t.Errorf("covers: there is no decision record %s", reference)
			}
		} else if !known[reference] {
			t.Errorf("covers: docs/design.md defines no requirement %q", reference)
		}
	}
	t.Logf("covers: %s", strings.Join(references, ", "))
}
