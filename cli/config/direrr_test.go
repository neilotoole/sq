package config_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/testh/tu"
)

func TestWrapDirErr(t *testing.T) {
	const msg = "acquire config lock"
	dir := tu.TempDir(t)
	newFile := filepath.Join(dir, "new.lock")
	existingFile := filepath.Join(dir, "existing.lock")
	require.NoError(t, os.WriteFile(existingFile, nil, 0o600))
	newDir := filepath.Join(dir, "a", "b")

	notWritable := "config directory isn't writable: " + dir
	testCases := []struct {
		name string
		dir  string
		err  error

		// wantHuman is the message for the user. If empty, it's the same as the
		// full error.
		wantHuman string
	}{
		{
			name:      "permission_new_file",
			dir:       dir,
			err:       &fs.PathError{Op: "open", Path: newFile, Err: syscall.EACCES},
			wantHuman: notWritable,
		},
		{
			// The problem is the file, and not its directory.
			name: "permission_existing_file",
			dir:  dir,
			err:  &fs.PathError{Op: "open", Path: existingFile, Err: syscall.EACCES},
		},
		{
			// MkdirAll fails on the first dir that it can't create.
			name:      "permission_mkdir",
			dir:       newDir,
			err:       &fs.PathError{Op: "mkdir", Path: filepath.Dir(newDir), Err: syscall.EACCES},
			wantHuman: "can't create config directory: " + newDir,
		},
		{
			// The path that a rename fails on isn't known, so it may not be the dir.
			name: "permission_rename",
			dir:  dir,
			err:  &os.LinkError{Op: "rename", Old: newFile, New: existingFile, Err: syscall.EACCES},
		},
		{
			name:      "read_only_fs_new_file",
			dir:       dir,
			err:       &fs.PathError{Op: "open", Path: newFile, Err: errReadOnlyFS},
			wantHuman: notWritable,
		},
		{
			name:      "read_only_fs_existing_file",
			dir:       dir,
			err:       &fs.PathError{Op: "open", Path: existingFile, Err: errReadOnlyFS},
			wantHuman: notWritable,
		},
		{
			name:      "read_only_fs_mkdir",
			dir:       newDir,
			err:       &fs.PathError{Op: "mkdir", Path: filepath.Dir(newDir), Err: errReadOnlyFS},
			wantHuman: "can't create config directory: " + newDir,
		},
		{
			name: "other_error",
			dir:  dir,
			err:  errz.New("locked by other process"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := config.WrapDirErr(errz.Err(tc.err), tc.dir, msg)
			require.ErrorIs(t, got, tc.err)
			// The full error is kept for the log.
			fullMsg := msg + ": " + tc.err.Error()
			require.EqualError(t, got, fullMsg)
			if tc.wantHuman == "" {
				tc.wantHuman = fullMsg
			}
			require.Equal(t, tc.wantHuman, errz.HumanMessage(got))
		})
	}

	require.NoError(t, config.WrapDirErr(nil, dir, msg))
}
