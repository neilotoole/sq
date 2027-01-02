//go:build !windows

package ioz

import (
	"os"

	renameio "github.com/google/renameio/v2"
)

func writeFilePrivate(fp string, data []byte) error {
	// Don't use renameio.WriteFile: it keeps the permissions of an existing file.
	f, err := renameio.NewPendingFile(fp, renameio.WithStaticPermissions(RWPerms))
	if err != nil {
		return err
	}
	defer func() { _ = f.Cleanup() }()

	if _, err = f.Write(data); err != nil {
		return err
	}
	return f.CloseAtomicallyReplace()
}

// writeFileNoFlush does what renameio.WriteFile does, except for the flush.
func writeFileNoFlush(fp string, data []byte, mode os.FileMode) error {
	f, err := renameio.NewPendingFile(fp, renameio.WithPermissions(mode), renameio.WithExistingPermissions())
	if err != nil {
		return err
	}
	defer func() { _ = f.Cleanup() }()

	if _, err = f.Write(data); err != nil {
		return err
	}
	// Not f.CloseAtomicallyReplace, which flushes.
	if err = f.File.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), fp)
}
