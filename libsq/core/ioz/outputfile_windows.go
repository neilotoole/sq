package ioz

import "os"

// keepOwner does nothing on Windows, where permissions don't involve a group.
func keepOwner(string, os.FileInfo) bool { return true }
