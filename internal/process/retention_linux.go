package process

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"os"
)

// ReleasedChildren reports whether the runner recorded the ordinary exit
// required to release kept children. The caller holds the runner lock.
func (d Dir) ReleasedChildren() bool {
	req, err := d.ReadRequest()
	if err != nil || !req.KeepsLeftovers() {
		return false
	}
	// Load also accepts agent verdicts and skips malformed journal lines.
	// Neither a verdict nor a partial or contradictory journal proves release.
	// A late stop request outside the journal does not revoke an exit.
	data, err := os.ReadFile(d.runnerFile())
	if err != nil || !bytes.HasSuffix(data, []byte("\n")) {
		return false
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	// Recording the start may have failed even when the final write succeeded.
	if len(lines) > 2 {
		return false
	}
	var e Event
	for i, line := range lines {
		e = Event{}
		// Match readEvents' field names so a case variant cannot override
		// a value there while passing here as an unknown additive field.
		err := json.Unmarshal(line, &e, json.MatchCaseInsensitiveNames(true), jsonv1.MatchCaseSensitiveDelimiter(true))
		if err != nil || e.Format != formatVersion || e.Time.IsZero() || e.Reason != "" || e.LeftoverStopped != 0 {
			return false
		}
		if i < len(lines)-1 && e.Event != eventStarted {
			return false
		}
	}
	return e.Event == eventFinished && e.Outcome == OutcomeExited && e.ExitCode != nil
}
