package ioz

import "os"

// keepOwner does nothing on Windows.
func keepOwner(string, os.FileInfo) {}
