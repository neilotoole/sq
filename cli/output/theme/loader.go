package theme

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/themes"
)

// UserDirName is the name of the user themes dir, inside sq's config dir.
const UserDirName = "themes"

// Ext is the theme file extension. A user theme's file can also end in
// [AltExt].
const Ext = ".yml"

// AltExt is the other extension a user theme's file can have. A file with
// [Ext] takes precedence over one with AltExt of the same name.
const AltExt = ".yaml"

// ErrNotFound is returned when a theme doesn't exist.
var ErrNotFound = errors.New("not found")

// Loader finds and loads themes: the built-in themes, and user themes in a
// directory. A user theme with the same name as a built-in shadows it.
type Loader struct {
	// builtin holds the built-in theme files.
	builtin fs.FS

	// UserDir is the user themes dir, typically <config dir>/themes. If
	// empty, only built-in themes are available.
	UserDir string
}

// NewLoader returns a Loader for the embedded built-in themes and the user
// themes in userDir. If userDir is empty, there are no user themes.
func NewLoader(userDir string) *Loader {
	return &Loader{builtin: themes.FS, UserDir: userDir}
}

// Entry describes a theme found by [Loader.List], or a file in the user
// themes dir that isn't a usable theme.
type Entry struct {
	// Name is the theme name. For a flagged file, it's the file name.
	Name string

	// Path is the user file's path; empty for a built-in theme.
	Path string

	// Flag explains why a file in the user themes dir was skipped, e.g.
	// "ignored: default is reserved". Empty for a usable theme.
	Flag string

	// Builtin is true for a built-in theme.
	Builtin bool

	// Shadows is true for a user theme that shadows a built-in theme of the
	// same name.
	Shadows bool
}

// builtinNames returns the names of the built-in themes, sorted.
func (l *Loader) builtinNames() []string {
	ents, err := fs.ReadDir(l.builtin, ".")
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		if name, ok := strings.CutSuffix(e.Name(), Ext); ok && !e.IsDir() && ValidName(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// userFiles returns the user themes dir's entries: usable themes keyed by
// name, and flagged files. A missing dir has no entries.
func (l *Loader) userFiles() (usable map[string]string, flagged []Entry, err error) {
	usable = map[string]string{}
	if l.UserDir == "" {
		return usable, nil, nil
	}

	ents, err := os.ReadDir(l.UserDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return usable, nil, nil
		}
		return nil, nil, errz.Wrapf(err, "read themes dir")
	}

	// A .yml file takes precedence over a .yaml file of the same name.
	yml := map[string]bool{}
	for _, e := range ents {
		if name, ok := strings.CutSuffix(e.Name(), Ext); ok && l.isFile(e) {
			yml[name] = true
		}
	}

	for _, e := range ents {
		fname := e.Name()
		if strings.HasPrefix(fname, ".") || e.IsDir() {
			continue
		}
		path := filepath.Join(l.UserDir, fname)
		if !l.isFile(e) {
			// Such as a named pipe, which would block reading it.
			flagged = append(flagged, Entry{Name: fname, Path: path, Flag: "skipped: not a regular file"})
			continue
		}
		name, ok := strings.CutSuffix(fname, Ext)
		isAlt := false
		if !ok {
			name, ok = strings.CutSuffix(fname, AltExt)
			isAlt = ok
		}
		switch {
		case !ok:
			flagged = append(flagged, Entry{Name: fname, Path: path, Flag: "skipped: not a .yml or .yaml file"})
		case isAlt && yml[name]:
			flagged = append(flagged, Entry{
				Name: fname, Path: path,
				Flag: "skipped: " + name + Ext + " has the same name",
			})
		case !ValidName(name):
			flagged = append(flagged, Entry{
				Name: fname, Path: path,
				Flag: "skipped: theme names must be lowercase a-z, 0-9 and hyphens",
			})
		case name == DefaultName:
			flagged = append(flagged, Entry{Name: fname, Path: path, Flag: "ignored: default is reserved"})
		default:
			usable[name] = path
		}
	}
	return usable, flagged, nil
}

// List returns the available themes, sorted by name: the union of built-in
// and user themes, with a user theme listed instead of a built-in it
// shadows. Flagged files in the user themes dir follow.
func (l *Loader) List() ([]Entry, error) {
	usable, flagged, err := l.userFiles()
	if err != nil {
		return nil, err
	}

	builtins := l.builtinNames()
	var entries []Entry
	for _, name := range builtins {
		if _, ok := usable[name]; ok && name != DefaultName {
			continue
		}
		entries = append(entries, Entry{Name: name, Builtin: true})
	}
	for name, path := range usable {
		entries = append(entries, Entry{
			Name:    name,
			Path:    path,
			Shadows: slices.Contains(builtins, name),
		})
	}
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return append(entries, flagged...), nil
}

// Names returns the names of the available themes, sorted.
func (l *Loader) Names() []string {
	entries, err := l.List()
	if err != nil {
		return l.builtinNames()
	}
	var names []string
	for _, e := range entries {
		if e.Flag == "" {
			names = append(names, e.Name)
		}
	}
	return names
}

// isFile returns true if e, an entry in the user themes dir, is a regular
// file, or a symlink to one. A symlink that can't be followed counts as a
// file, so that reading it reports why.
func (l *Loader) isFile(e fs.DirEntry) bool {
	if e.Type()&fs.ModeSymlink == 0 {
		return e.Type().IsRegular()
	}
	fi, err := os.Stat(filepath.Join(l.UserDir, e.Name()))
	if err != nil {
		return true
	}
	return fi.Mode().IsRegular()
}

// readFile reads and parses theme name, from the user dir if user is true,
// else from the built-in themes, and returns the file and its contents. It
// returns ErrNotFound if there's no such theme, and a [ReadError] if the
// file can't be read.
func (l *Loader) readFile(name string, user bool) (*File, []byte, error) {
	if !user {
		data, err := fs.ReadFile(l.builtin, name+Ext)
		if err != nil {
			return nil, nil, errz.Wrapf(ErrNotFound, "theme %s", name)
		}
		f := ParseFile(name, data)
		f.Builtin = true
		return f, data, nil
	}

	usable, _, err := l.userFiles()
	if err != nil {
		return nil, nil, err
	}
	path, ok := usable[name]
	if !ok {
		return nil, nil, errz.Wrapf(ErrNotFound, "theme %s", name)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, errz.Err(&ReadError{Name: name, Path: path, Err: err})
	}
	f := ParseFile(name, data)
	f.Path = path
	return f, data, nil
}

// hasUser returns true if there's a usable user theme name.
func (l *Loader) hasUser(name string) bool {
	if name == DefaultName {
		return false
	}
	usable, _, err := l.userFiles()
	return err == nil && usable[name] != ""
}

// Load loads theme name and its extends chain. A user theme shadows a
// built-in of the same name, and extends naming the theme's own name refers
// to the built-in. It returns an error if the theme doesn't exist (wrapping
// [ErrNotFound]), or if it or a theme in its extends chain can't be used: a
// [ReadError], [BrokenError], [ExtendsError] or [CycleError], each naming
// the theme with the problem. The returned theme's [Theme.Problems] lists
// any warnings.
func (l *Loader) Load(name string) (*Theme, error) {
	if !ValidName(name) {
		return nil, errz.Errorf("invalid theme name %q", name)
	}

	type ident struct {
		name string
		user bool
	}

	var (
		chain   []*File
		seen    = map[ident]bool{}
		cur     = ident{name: name, user: l.hasUser(name)}
		builtin = Default().chain[0]
	)

	for {
		if cur.name == DefaultName && !cur.user {
			chain = append(chain, builtin)
			break
		}
		if seen[cur] {
			cerr := &CycleError{Name: name, At: cur.name}
			for _, f := range chain {
				if f.Name == cur.name && f.Builtin != cur.user {
					cerr.Path = f.Path
				}
			}
			return nil, errz.Err(cerr)
		}
		seen[cur] = true

		f, data, err := l.readFile(cur.name, cur.user)
		if err != nil {
			if len(chain) > 0 && errors.Is(err, ErrNotFound) {
				last := chain[len(chain)-1]
				return nil, errz.Err(&ExtendsError{Name: last.Name, Path: last.Path, Extends: cur.name})
			}
			return nil, err
		}
		if f.Broken() {
			return nil, errz.Err(&BrokenError{File: f, Data: data})
		}
		chain = append(chain, f)

		next := f.Extends
		if next == "" {
			next = DefaultName
		}
		switch next {
		case DefaultName:
			cur = ident{name: DefaultName}
		case cur.name:
			// A user theme extending its own name means the built-in.
			cur = ident{name: next}
		default:
			cur = ident{name: next, user: l.hasUser(next)}
		}
	}

	return &Theme{chain: chain}, nil
}

// FromFile returns a theme made of f with the built-in default as its
// parent. f's extends is ignored. It's for tests and tools; use
// [Loader.Load] to load a named theme.
func FromFile(f *File) (*Theme, error) {
	if f.Broken() {
		return nil, &BrokenError{File: f}
	}
	return &Theme{chain: []*File{f, Default().chain[0]}}, nil
}

// BrokenError is returned when a theme file is broken.
type BrokenError struct {
	// File is the broken file, which can be a theme's parent's.
	File *File

	// Data is the file's contents, as read when it was loaded, or nil if
	// it isn't known.
	Data []byte
}

// Error implements error.
func (e *BrokenError) Error() string {
	var msgs []string
	for _, p := range e.File.Problems {
		if p.Severity == SeverityBroken {
			msgs = append(msgs, p.String())
		}
	}
	return "theme " + e.File.Name + ": " + strings.Join(msgs, "; ")
}

// ReadError is returned when a theme file, a theme's own or one in its
// extends chain, can't be read.
type ReadError struct {
	// Err is the error reading the file.
	Err error

	// Name is the theme whose file can't be read.
	Name string

	// Path is the file's path.
	Path string
}

// Error implements error.
func (e *ReadError) Error() string {
	return "read theme " + e.Name + ": " + e.Err.Error()
}

// Unwrap returns the error reading the file.
func (e *ReadError) Unwrap() error {
	return e.Err
}

// ExtendsError is returned when a theme, the one loaded or one in its
// extends chain, extends a theme that doesn't exist.
type ExtendsError struct {
	// Name is the theme whose extends names the missing theme.
	Name string

	// Path is the file of theme Name, or empty for a built-in theme.
	Path string

	// Extends is the name of the missing theme.
	Extends string
}

// Error implements error.
func (e *ExtendsError) Error() string {
	return "theme " + e.Name + ": extends: theme " + e.Extends + " not found"
}

// CycleError is returned when a theme's extends chain loops back on
// itself.
type CycleError struct {
	// Name is the theme loaded.
	Name string

	// At is the theme the chain loops back to. It's Name if the theme is
	// part of the loop, else a theme it extends.
	At string

	// Path is the file of theme At, or empty for a built-in theme.
	Path string
}

// Error implements error.
func (e *CycleError) Error() string {
	return "theme " + e.Name + ": extends: cycle at theme " + e.At
}

// Default returns the built-in default theme. It panics if the embedded file
// is missing or broken, which a test guards against.
func Default() *Theme {
	return defaultTheme()
}

var defaultTheme = sync.OnceValue(func() *Theme {
	data, err := fs.ReadFile(themes.FS, DefaultName+Ext)
	if err != nil {
		panic(errz.Wrap(err, "built-in default theme"))
	}
	f := ParseFile(DefaultName, data)
	f.Builtin = true
	if f.Broken() {
		panic(&BrokenError{File: f})
	}
	return &Theme{chain: []*File{f}}
})
