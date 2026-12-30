//go:build !windows

package ioz

import renameio "github.com/google/renameio/v2"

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
