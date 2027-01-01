package erdimgw

import (
	"io/fs"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// realFonts wraps the machine's fonts to leave out the Last Resort font, which
// is part of macOS.
// That font has a placeholder for every character, so with it, zuzu draws the
// placeholder and never reports that a character is missing.
type realFonts struct {
	fs.FS
}

// ReadDir implements fs.ReadDirFS.
func (f realFonts) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.FS, name)
	return slices.DeleteFunc(entries, func(entry fs.DirEntry) bool {
		return strings.HasPrefix(entry.Name(), "LastResort")
	}), errz.Err(err)
}
