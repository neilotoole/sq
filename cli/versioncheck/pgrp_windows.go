package versioncheck

// IsProcessGroupLeader always returns true on Windows, which has no direct
// equivalent of a Unix process group.
func IsProcessGroupLeader() bool {
	return true
}
