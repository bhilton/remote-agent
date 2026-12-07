//go:build unix

package files

// inUse reports whether err means that another program has the file open
// in a way that forbids the operation. That cannot happen here.
func inUse(error) bool {
	return false
}
