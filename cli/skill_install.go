package cli

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/plugins"
)

const (
	skillMarker    = ".sq-skill.json"
	skillMissing   = "not installed"
	skillCurrent   = "current"
	skillOutdated  = "different build"
	skillModified  = "modified"
	skillUnmanaged = "not managed by sq"
)

type skillStamp struct {
	Version string `json:"version"`
	Hash    string `json:"sha256"`
}

// Include names, directories and file contents so that a refresh never silently
// removes an extra file. Record links as changes without following them.
func skillStampFor(files fs.FS) (skillStamp, error) {
	hash := sha256.New()
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return errz.Err(err)
		}
		if name == skillMarker {
			return nil
		}
		fmt.Fprintf(hash, "%q %s\n", name, d.Type())
		if d.Type().IsRegular() {
			data, readErr := fs.ReadFile(files, name)
			if readErr != nil {
				return errz.Err(readErr)
			}
			// Git may convert Markdown line endings on checkout.
			if path.Ext(name) == ".md" {
				data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
			}
			fmt.Fprintf(hash, "%x\n", sha256.Sum256(data))
		}
		return nil
	})
	if err != nil {
		return skillStamp{}, errz.Err(err)
	}
	return skillStamp{Version: buildinfo.Version, Hash: hex.EncodeToString(hash.Sum(nil))}, nil
}

type skillStatus struct {
	state, version string
}

func (s skillStatus) conflict() bool {
	return s.state == skillUnmanaged || s.state == skillModified
}

func (s skillStatus) String() string {
	if s.version == "" {
		return s.state
	}
	return fmt.Sprintf("%s (sq %s)", s.state, s.version)
}

func (t skillTarget) path() string {
	return filepath.Join(t.base, t.dir)
}

// checkSkillParent checks the nearest existing ancestor before installing
// either target. Windows can report a missing path below a regular file.
func checkSkillParent(dir string, lstat, stat func(string) (os.FileInfo, error)) error {
	for {
		_, err := lstat(dir)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) || dir == filepath.Dir(dir) {
			return errz.Err(err)
		}
		dir = filepath.Dir(dir)
	}

	// Follow the link now so a dangling symlink fails the check.
	info, err := stat(dir)
	if err != nil {
		return errz.Err(err)
	}
	if !info.IsDir() {
		return errz.Errorf("%s is not a directory", dir)
	}
	return nil
}

func (t skillTarget) check(want skillStamp) (skillStatus, error) {
	root, err := os.OpenRoot(t.base)
	if errors.Is(err, fs.ErrNotExist) {
		return skillStatus{state: skillMissing}, checkSkillParent(t.base, os.Lstat, os.Stat)
	}
	if err != nil {
		return skillStatus{}, errz.Err(err)
	}
	defer root.Close()
	return checkSkill(root, t.dir, want)
}

func checkSkill(root *os.Root, dir string, want skillStamp) (skillStatus, error) {
	info, err := root.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return skillStatus{state: skillMissing}, checkSkillParent(filepath.Dir(dir), root.Lstat, root.Stat)
	}
	if err != nil {
		return skillStatus{}, errz.Err(err)
	}
	unmanaged := skillStatus{state: skillUnmanaged}
	if !info.IsDir() {
		return unmanaged, nil
	}
	marker := path.Join(dir, skillMarker)
	info, err = root.Lstat(marker)
	if errors.Is(err, fs.ErrNotExist) {
		return unmanaged, nil
	}
	if err != nil {
		return skillStatus{}, errz.Err(err)
	}
	if !info.Mode().IsRegular() {
		return unmanaged, nil
	}
	data, err := root.ReadFile(marker)
	if err != nil {
		return skillStatus{}, errz.Err(err)
	}
	var stamp skillStamp
	if err = json.Unmarshal(data, &stamp); err != nil {
		return skillStatus{}, errz.Wrapf(err, "invalid skill marker %s", marker)
	}
	if stamp.Version == "" || stamp.Hash == "" {
		return unmanaged, nil
	}
	files, err := fs.Sub(root.FS(), dir)
	if err != nil {
		return skillStatus{}, errz.Err(err)
	}
	got, err := skillStampFor(files)
	if err != nil {
		return skillStatus{}, err
	}
	switch {
	case stamp.Hash != got.Hash:
		return skillStatus{state: skillModified, version: stamp.Version}, nil
	case stamp != want:
		return skillStatus{state: skillOutdated, version: stamp.Version}, nil
	default:
		return skillStatus{state: skillCurrent, version: stamp.Version}, nil
	}
}

// Stage beside the destination so a failed copy leaves the old skill intact.
// Root confines writes to the selected scope even with symlinked skill directories.
func (t skillTarget) install(want skillStamp) error {
	if err := os.MkdirAll(t.base, 0o755); err != nil {
		return errz.Err(err)
	}
	root, err := os.OpenRoot(t.base)
	if err != nil {
		return errz.Err(err)
	}
	defer root.Close()
	status, err := checkSkill(root, t.dir, want)
	if err != nil {
		return err
	}
	if status.conflict() {
		return errz.New(status.String())
	}
	if status.state == skillCurrent {
		return nil
	}

	parent := path.Dir(t.dir)
	if err = root.MkdirAll(parent, 0o755); err != nil {
		return errz.Err(err)
	}
	stage := path.Join(parent, ".sq-"+rand.Text())
	if err = root.Mkdir(stage, 0o755); err != nil {
		return errz.Err(err)
	}
	defer func() { _ = root.RemoveAll(stage) }()
	if err = writeSkill(root, stage, want); err != nil {
		return err
	}
	if status.state == skillMissing {
		return errz.Err(root.Rename(stage, t.dir))
	}

	backup := stage + ".old"
	if err = root.Rename(t.dir, backup); err != nil {
		return errz.Err(err)
	}
	// Check the directory we actually moved before discarding it. Someone
	// could have changed the destination while the copy was in progress.
	moved, err := checkSkill(root, backup, want)
	if err == nil && moved != status {
		err = errz.New("skill changed during installation")
	}
	if err == nil {
		err = errz.Err(root.Rename(stage, t.dir))
	}
	if err != nil {
		return errz.Combine(err, errz.Wrapf(root.Rename(backup, t.dir), "restore skill from %s", backup))
	}
	return errz.Err(root.RemoveAll(backup))
}

func writeSkill(root *os.Root, dir string, stamp skillStamp) error {
	files := plugins.Skill()
	names, err := skillFiles()
	if err != nil {
		return err
	}
	for _, name := range names {
		data, readErr := fs.ReadFile(files, name)
		if readErr != nil {
			return errz.Err(readErr)
		}
		dst := path.Join(dir, name)
		if err = root.MkdirAll(path.Dir(dst), 0o755); err != nil {
			return errz.Err(err)
		}
		if err = root.WriteFile(dst, data, 0o644); err != nil {
			return errz.Err(err)
		}
	}
	data, err := json.Marshal(stamp)
	if err != nil {
		return errz.Err(err)
	}
	return errz.Err(root.WriteFile(path.Join(dir, skillMarker), append(data, '\n'), 0o644))
}
