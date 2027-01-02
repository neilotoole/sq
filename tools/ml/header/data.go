package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/neilotoole/sq/libsq/core/errz"
)

//go:embed data.json
var dataJSON []byte

// dataList is data.json: the files of the data snapshot.
type dataList struct {
	// BaseURL is where the files can be downloaded from.
	BaseURL string     `json:"base_url"`
	Files   []dataFile `json:"files"`
}

type dataFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// dataCmd puts every file of data.json in -dir, and checks its checksum. It
// copies a file from -from if that has it, and downloads it if not.
func dataCmd(fs *flag.FlagSet, args []string, out io.Writer) error {
	dir := fs.String("dir", ".data", "directory to put the files in")
	from := fs.String("from", os.Getenv("SQ_ML_DATA"), "directory to copy the files from (envar SQ_ML_DATA)")
	if err := fs.Parse(args); err != nil {
		return errz.Err(err)
	}
	var list dataList
	if err := json.Unmarshal(dataJSON, &list); err != nil {
		return errz.Wrap(err, "data.json")
	}
	if err := os.MkdirAll(*dir, 0o750); err != nil {
		return errz.Err(err)
	}
	var total int64
	for _, f := range list.Files {
		path := filepath.Join(*dir, f.Name)
		if sum, err := checksum(path); err == nil && sum == f.SHA256 {
			total += sizeOf(path)
			continue
		}
		if err := fetch(list.BaseURL, *from, f.Name, path); err != nil {
			return err
		}
		sum, err := checksum(path)
		if err != nil {
			return err
		}
		if sum != f.SHA256 {
			return errz.Errorf("%s: its checksum is %s, but data.json has %s", path, sum, f.SHA256)
		}
		size := sizeOf(path)
		total += size
		logSuccess(out, "Got "+f.Name, megabytes(size))
	}
	logSuccess(out, "Data is complete", fmt.Sprintf("%d files, %s", len(list.Files), megabytes(total)))
	return nil
}

func sizeOf(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func megabytes(n int64) string { return fmt.Sprintf("%.0f MB", float64(n)/1e6) }

// fetch writes the file called name to path, from the directory from or else from
// baseURL.
func fetch(baseURL, from, name, path string) (err error) {
	var src io.ReadCloser
	size := int64(-1)
	if from != "" {
		f, openErr := os.Open(filepath.Join(from, name))
		switch {
		case openErr == nil:
			src = f
		case baseURL == "" || !errors.Is(openErr, os.ErrNotExist):
			return errz.Err(openErr)
		}
	}
	switch {
	case src != nil:
	case baseURL != "":
		resp, getErr := http.Get(baseURL + name) //nolint:noctx // A command line tool, which Ctrl-C ends.
		if getErr != nil {
			return errz.Err(getErr)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return errz.Errorf("%s%s: %s: or set SQ_ML_DATA to a directory with the files",
				baseURL, name, resp.Status)
		}
		src, size = resp.Body, resp.ContentLength
	default:
		return errz.Errorf("%s: the data isn't published yet: set SQ_ML_DATA to a directory with the files", name)
	}
	defer src.Close()

	part := path + ".part"
	dst, err := os.Create(part)
	if err != nil {
		return errz.Err(err)
	}
	r, stop := showProgress("Getting "+name, size, src)
	_, err = io.Copy(dst, r)
	stop()
	if err != nil {
		_ = dst.Close()
		_ = os.Remove(part)
		return errz.Wrap(err, name)
	}
	if err = dst.Close(); err != nil {
		return errz.Err(err)
	}
	return errz.Err(os.Rename(part, path))
}

func checksum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", errz.Err(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", errz.Wrap(err, path)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
