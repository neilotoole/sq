// Package usertemp locates and creates the current user's own sq temp dir.
//
// On Linux, the system temp dir is usually /tmp, which all users share. If sq
// used a fixed name there, such as /tmp/sq, the dir would belong to the first
// user to run sq, and sq would fail for everyone else. That includes the user
// who installs sq with sudo, and then runs it as themselves. So the dir's name
// includes the user's ID, and [Make] checks that the dir really is the user's.
//
// The package is imported by cli/output/erdimgw/internal/gvtemp, whose init
// func must run early. For that reason, it imports only a few packages from the
// standard library, and so returns plain errors, not errz errors. See gvtemp
// before adding an import.
package usertemp

import (
	"os"
	"path/filepath"
)

// Dir returns the path of the current user's sq temp dir. It's in the system
// temp dir, and is named "sq-UID", or "sq" on Windows, where the system temp
// dir is already the user's own. The dir may not exist: see [Make].
func Dir() string {
	return filepath.Join(os.TempDir(), dirName())
}

// Make creates the dir that [Dir] returns, if it doesn't exist, and returns its
// path. It returns an error if the dir belongs to another user, or isn't a dir.
// Another user could otherwise create it first, and then read or replace the
// files that sq puts there.
func Make() (string, error) {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := secure(dir, os.Geteuid()); err != nil {
		return "", err
	}
	return dir, nil
}
