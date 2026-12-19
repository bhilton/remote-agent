package follow

import (
	"errors"
	"io"
	"maps"
	"slices"

	"github.com/bhilton/remote-agent/internal/files"
)

func sortedKeys(paths map[string]files.Identity) []string {
	return slices.Sorted(maps.Keys(paths))
}

// read delivers what the followed files hold past their offsets, and gives
// up ending files after draining them or encountering a read error. It reports
// whether it stopped because the pass has delivered as much as it may.
func (f *Follower) read(send func(Event) error) (more bool, err error) {
	budget := passBudget
	count := len(f.files)
	if count == 0 {
		return false, nil
	}
	// An end checkpoint never needs a delivery buffer.
	if f.buffer == nil {
		f.buffer = make([]byte, chunkSize+trailLength)
	}
	start := f.next % count
	var ended []*followed
	for step := range count {
		file := f.files[(start+step)%count]
		done, err := f.readFile(send, file, &budget)
		if err != nil {
			return false, err
		}
		if done {
			// Given up after the loop, which goes through the files by
			// their place in the list.
			ended = append(ended, file)
		}
		if budget <= 0 {
			// The next pass starts with the file after this one.
			f.next = (start + step + 1) % count
			more = true
			break
		}
	}
	f.giveUp(ended)
	return more, nil
}

// giveUp closes files and takes them out of the followed ones.
func (f *Follower) giveUp(ended []*followed) {
	if len(ended) == 0 {
		return
	}
	for _, file := range ended {
		_ = file.file.Close()
	}
	f.files = slices.DeleteFunc(f.files, func(file *followed) bool { return slices.Contains(ended, file) })
	// The places in the list have changed, so the turns start over.
	f.next = 0
}

// readFile delivers what one file holds past its offset, as far as the
// budget goes. Only ending files are given up, on EOF or a read failure.
func (f *Follower) readFile(send func(Event) error, file *followed, budget *int) (done bool, err error) {
	held, err := files.Inspect(file.file)
	if err != nil {
		return file.ending != "", file.reportFailure(send, err)
	}
	if held.Size < file.offset {
		// Emptied in place, as a rotation that copies the log away does.
		// What was appended since the last pass and before that is gone.
		if err := restart(send, file); err != nil {
			return false, err
		}
	}
	for *budget > 0 {
		at := file.offset
		data, readErr := file.next(f.buffer)
		if errors.Is(readErr, errRewritten) {
			// Emptied and written again, as far as the offset or past it,
			// so that the size did not show it.
			if err := restart(send, file); err != nil {
				return false, err
			}
			continue
		}
		if len(data) > 0 {
			*budget -= len(data)
			if err := send(Event{Kind: Data, File: file.number, Offset: at, Data: data}); err != nil {
				return false, err
			}
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return file.ending != "", file.reportFailure(send, readErr)
		}
		file.problem = ""
		if readErr != nil {
			if file.ending == "" {
				return false, nil
			}
			return true, send(Event{Kind: file.ending, File: file.number, Offset: file.offset})
		}
	}
	return false, nil
}

// restart delivers a file again from offset zero, because what it held
// before the offset is gone, and tells the client.
func restart(send func(Event) error, file *followed) error {
	file.reset()
	return send(Event{Kind: Truncated, File: file.number})
}

// reportFailure reports an ongoing failure once. Unless the file is
// ending, the next pass retries with the same handle and offset.
// Rediscovering the file by name would replay bytes already delivered.
func (file *followed) reportFailure(send func(Event) error, cause error) error {
	message := problemText(cause)
	if file.problem == message {
		return nil
	}
	file.problem = message
	return send(Event{Kind: Problem, File: file.number, Path: file.path, Message: message})
}
