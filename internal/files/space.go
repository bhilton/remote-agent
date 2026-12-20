package files

// Space reports the capacity and bytes available to the agent account
// on the filesystem serving the directory at path. It follows links.
func Space(path string) (total, available uint64, err error) {
	// Statfs also accepts regular files, but the caller needs a directory.
	if err := requireDirectory(path); err != nil {
		return 0, 0, err
	}
	return filesystemSpace(path)
}
