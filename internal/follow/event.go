package follow

// Kinds of events.
const (
	// Found: a file that matches a pattern is followed from now on. The
	// event gives the file its number, which later events use, and says
	// from which offset its content is delivered.
	Found = "found"
	// Data: bytes of a file, starting at the given offset.
	Data = "data"
	// Renamed: a followed file has a new name, which matches a pattern as
	// well. It is still followed.
	Renamed = "renamed"
	// Rotated: a followed file has lost its name to another file, or was
	// found again under a name that matches no pattern. It was delivered to
	// its end, and nothing more comes for it.
	Rotated = "rotated"
	// Truncated: a followed file has become shorter, or was emptied and
	// written again, so that it no longer holds what was delivered before
	// the offset, even when it is as long as before or longer. Its content
	// is delivered again from offset zero.
	Truncated = "truncated"
	// Removed: a followed file was removed. It was delivered to its end,
	// and nothing more comes for it.
	Removed = "removed"
	// Lost: a file that the cursor names cannot be found any more, so what
	// it held past the cursor's offset cannot be delivered.
	Lost = "lost"
	// Problem: a file that matches cannot be followed, or the request
	// follows as many files as it may.
	Problem = "error"
	// Cursor: where the client goes on from. It ends a group of events.
	Cursor = "cursor"
)

// Event is one thing a Follower has to say.
type Event struct {
	// Kind is one of the constants above.
	Kind string
	// File is the number of the file the event is about, from one on. It
	// is zero for an event that is about no followed file.
	File int
	// Path is the name of the file. Found, Renamed, Lost and Problem have
	// one.
	Path string
	// Offset is where the bytes of a Data event start, where delivery
	// starts after Found, what was last delivered before Lost, and the
	// size the file had when it ended with Rotated or Removed, so that a
	// client can tell that it holds all of the file.
	Offset int64
	// Data is the bytes of a Data event. It is valid until the function
	// that received the event returns.
	Data []byte
	// Message explains a Problem, for people.
	Message string
	// Cursor is the cursor of a Cursor event.
	Cursor string
}
