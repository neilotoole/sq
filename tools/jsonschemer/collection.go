package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const (
	baseURL      = "https://sq.io/jsonschema/"
	catalogFile  = "schemacatalog.json"
	revisionFile = "REVISION"
	manifestFile = "revisions.json"
)

var revisionPattern = regexp.MustCompile(`^rev[1-9][0-9]*$`)

// collection holds exactly the revision, command schemas and catalog, with slash paths.
type collection map[string][]byte

func (c collection) equal(other collection) bool { return maps.EqualFunc(c, other, bytes.Equal) }

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, errz.Err(err)
	}
	return buf.Bytes(), nil
}

func readRevision(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, revisionFile))
	if err != nil {
		return "", errz.Err(err)
	}
	rev := strings.TrimSuffix(string(data), "\n")
	if len(data) != len(rev)+1 || (rev != "dev" && !revisionPattern.MatchString(rev)) {
		return "", errz.Errorf("invalid REVISION %q", data)
	}
	return rev, nil
}

func readCollection(dir string) (collection, error) {
	files := collection{}
	for _, name := range []string{revisionFile, catalogFile} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, errz.Err(err)
		}
		files[name] = data
	}
	cmd := filepath.Join(dir, "cmd")
	err := filepath.WalkDir(cmd, func(path string, d fs.DirEntry, err error) error {
		if path == cmd && os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return errz.Err(err)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return errz.Errorf("unexpected symlink %s", path)
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".schema.json") {
			return errz.Errorf("unexpected file %s", path)
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return errz.Err(err)
		}
		files[filepath.ToSlash(rel)], err = os.ReadFile(path) //nolint:gosec // Trusted checkout, symlinks rejected.
		return errz.Err(err)
	})
	return files, errz.Err(err)
}

func (c collection) write(dir string) error {
	old, err := readCollection(dir)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(c)) {
		if bytes.Equal(old[name], c[name]) {
			continue
		}
		path := filepath.Join(dir, name)
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return errz.Err(err)
		}
		if err = os.WriteFile(path, c[name], 0o644); err != nil { //nolint:gosec // Published files.
			return errz.Err(err)
		}
	}
	for name := range old {
		if _, ok := c[name]; !ok {
			if err = os.Remove(filepath.Join(dir, name)); err != nil {
				return errz.Err(err)
			}
		}
	}
	return nil
}
