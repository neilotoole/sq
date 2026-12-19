package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const archiveName = "sq-jsonschema.tar"

type archiveInfo struct { //nolint:govet // Stable manifest field order.
	Name   string `json:"name"`
	URL    string `json:"url"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// snapshot contains every input to the archive. Supporting files belong to the
// originating release even when a later checkout has edited its README.
type snapshot struct {
	files           collection
	license, readme []byte
}

func fromDisk(root string, files collection) (snapshot, error) {
	license, err := os.ReadFile(filepath.Join(root, "LICENSE"))
	if err != nil {
		return snapshot{}, errz.Err(err)
	}
	readme, err := os.ReadFile(filepath.Join(root, "jsonschema", "README.md"))
	if err != nil {
		return snapshot{}, errz.Err(err)
	}
	return snapshot{files, license, readme}, nil
}

func (s snapshot) archive() ([]byte, error) {
	entries := map[string][]byte{
		"sq-jsonschema/":        nil,
		"sq-jsonschema/LICENSE": s.license, "sq-jsonschema/README.md": s.readme,
	}
	for name, data := range s.files {
		if name != revisionFile && name != catalogFile &&
			(!strings.HasPrefix(name, "cmd/") || !strings.HasSuffix(name, ".schema.json")) {
			return nil, errz.Errorf("invalid archive member %q", name)
		}
		if path.Clean(name) != name || strings.Contains(name, "\\") {
			return nil, errz.Errorf("invalid path %q", name)
		}
		full := "sq-jsonschema/" + name
		entries[full] = data
		for dir := path.Dir(full); dir != "."; dir = path.Dir(dir) {
			entries[dir+"/"] = nil
		}
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		data := entries[name]
		h := &tar.Header{
			Name: name, Typeflag: tar.TypeReg, Mode: 0o644,
			ModTime: time.Unix(0, 0).UTC(), Size: int64(len(data)), Format: tar.FormatUSTAR,
		}
		if strings.HasSuffix(name, "/") {
			h.Typeflag = tar.TypeDir
			h.Mode = 0o755
		}
		if err := tw.WriteHeader(h); err != nil {
			return nil, errz.Err(err)
		}
		if len(data) > 0 {
			if _, err := tw.Write(data); err != nil {
				return nil, errz.Err(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		return nil, errz.Err(err)
	}
	return buf.Bytes(), nil
}

func describe(version string, data []byte) archiveInfo {
	return archiveInfo{
		Name: archiveName, URL: "https://github.com/neilotoole/sq/releases/download/" + version + "/" + archiveName,
		Size: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
	}
}
