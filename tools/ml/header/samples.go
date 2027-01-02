package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/neilotoole/sq/internal/headerdetect"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
)

// maxRows is how many rows sq looks at: the default of ingest.sample-size.
const maxRows = 256

// sample is the start of a CSV file: one line of a data file.
type sample struct {
	ID    string `json:"id"`
	Group string `json:"group"` // Training keeps the files of a group together.
	Text  string `json:"text"`
	// Label is "data" for a file that has no header row. It's blank otherwise.
	Label string `json:"label,omitempty"`
	// Cut is the byte offset where the copy without the first three rows starts.
	Cut int `json:"cut"`
}

// crFilterReader turns a lone "\r" into "\n", as the CSV driver of sq does.
type crFilterReader struct{ r io.Reader }

func (r *crFilterReader) Read(p []byte) (n int, err error) {
	n, err = r.r.Read(p)
	for i := range n {
		if p[i] == '\r' && (i+1 >= n || p[i+1] != '\n') {
			p[i] = '\n'
		}
	}
	return n, err
}

// readRows reads up to maxRows rows of CSV, as sq does.
func readRows(text string) ([][]string, error) {
	cr := csv.NewReader(&crFilterReader{r: strings.NewReader(strings.TrimPrefix(text, "\ufeff"))})
	var rows [][]string
	for len(rows) < maxRows {
		row, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errz.Err(err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// fileCopy is a sample as it is, or without its first three rows.
type fileCopy struct {
	err    error
	name   string // "header" or "data"
	rows   [][]string
	header bool // Whether the first row is a header.
}

// copiesOf returns the two copies of s. If language isn't blank, the words are
// replaced with made-up ones; see disguise.go.
func copiesOf(s *sample, language string) ([]*fileCopy, error) {
	if s.Cut < 1 || s.Cut > len(s.Text) {
		return nil, errz.Errorf("cut is %d, but has to be from 1 to %d, the length of the text", s.Cut, len(s.Text))
	}
	copies := []*fileCopy{{name: "header", header: s.Label != "data"}, {name: "data"}}
	copies[0].rows, copies[0].err = readRows(s.Text)
	copies[1].rows, copies[1].err = readRows(s.Text[s.Cut:])
	if language != "" {
		for _, c := range copies {
			var err error
			if c.rows, err = disguised(c.rows, language); err != nil {
				return nil, err
			}
		}
	}
	return copies, nil
}

// table is a copy that is cut to a number of rows, with all columns or only the
// text columns.
type table struct {
	copy   *fileCopy
	view   string // "all" or "text"
	rows   [][]string
	limit  int
	title  bool // The first row is a title over the table, not a header.
	unread bool // sq can't read the copy.
}

// tablesOf cuts the copies to each limit, and returns them in the views "all" and
// "text". There's no view "text" if a copy can't be read, or if no column is text.
func tablesOf(copies []*fileCopy, limits []int) ([]table, error) {
	var out []table
	readable := copies[0].err == nil && copies[1].err == nil
	for _, limit := range limits {
		cut := func(c *fileCopy) [][]string { return c.rows[:min(len(c.rows), limit)] }
		for _, view := range []string{"all", "text"} {
			var keep []bool // nil for all columns.
			if view == "text" {
				if !readable {
					continue
				}
				var err error
				if keep, err = textColumns(cut(copies[0])); err != nil {
					return nil, err
				}
				if keep == nil {
					continue
				}
			}
			for _, c := range copies {
				t := table{copy: c, view: view, limit: limit, unread: c.err != nil}
				if !t.unread {
					t.rows = pickColumns(cut(c), keep)
					t.title = c.name == "header" && len(t.rows) > 0 && isTitle(t.rows[0])
				}
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// textColumns picks the columns with text below the first row, or returns nil if
// there are none.
func textColumns(rows [][]string) ([]bool, error) {
	if len(rows) < 2 || len(rows[0]) == 0 {
		return nil, nil
	}
	below, err := headerdetect.DetectHeaderKinds(rows[1:])
	if err != nil {
		return nil, err
	}
	keep := make([]bool, len(rows[0]))
	var some bool
	for c := range keep {
		if c >= len(below) || below[c] != kind.Text {
			continue
		}
		for _, row := range rows[1:] {
			if c < len(row) && strings.TrimSpace(row[c]) != "" {
				keep[c], some = true, true
				break
			}
		}
	}
	if !some {
		return nil, nil
	}
	return keep, nil
}

func pickColumns(rows [][]string, keep []bool) [][]string {
	if keep == nil {
		return rows
	}
	out := make([][]string, len(rows))
	for i, row := range rows {
		for c, v := range row {
			if c < len(keep) && keep[c] {
				out[i] = append(out[i], v)
			}
		}
	}
	return out
}

// isTitle reports whether at most a quarter of a wide row is filled.
func isTitle(row []string) bool {
	var filled int
	for _, v := range row {
		if strings.TrimSpace(v) != "" {
			filled++
		}
	}
	return len(row) > 2 && 4*filled <= len(row)
}

// errStop is what the collect function of forEachSample returns if it needs no
// more samples.
var errStop = errors.New("stop")

// forEachSample calls do with every sample in the gzipped file at path, on all
// CPUs, and then calls collect with the results in the order of the file.
func forEachSample[T any](msg, path string, do func(*sample) (T, error), collect func(T) error) error {
	f, err := os.Open(path)
	if err != nil {
		return errz.Err(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return errz.Err(err)
	}
	r, stop := showProgress(msg, info.Size(), f)
	defer stop()
	gz, err := gzip.NewReader(r)
	if err != nil {
		return errz.Wrap(err, path)
	}

	type job struct {
		done chan struct{}
		err  error
		out  T
		line []byte
	}
	jobs, order := make(chan *job, 64), make(chan *job, 256)
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Go(func() {
			for j := range jobs {
				var s sample
				if j.err = json.Unmarshal(j.line, &s); j.err == nil {
					j.out, j.err = do(&s)
				}
				if j.err != nil {
					j.err = errz.Wrapf(j.err, "%s: sample %s", path, s.ID)
				}
				close(j.done)
			}
		})
	}
	var readErr error
	stopped := make(chan struct{})
	isStopped := func() bool {
		select {
		case <-stopped:
			return true
		default:
			return false
		}
	}
	go func() {
		r := bufio.NewReaderSize(gz, 1<<20)
		for !isStopped() {
			line, err := r.ReadBytes('\n')
			if len(bytes.TrimSpace(line)) > 0 {
				j := &job{line: line, done: make(chan struct{})}
				order <- j
				jobs <- j
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					readErr = errz.Wrap(err, path)
				}
				break
			}
		}
		close(jobs)
		wg.Wait()
		close(order)
	}()

	// Read all of order, even after an error, so that the goroutines end.
	var firstErr error
	for j := range order {
		<-j.done
		if firstErr != nil {
			continue
		}
		if firstErr = j.err; firstErr == nil {
			firstErr = collect(j.out)
		}
		if firstErr != nil {
			close(stopped)
		}
	}
	if errors.Is(firstErr, errStop) {
		firstErr = nil // But still return an error from reading.
	}
	return errz.Combine(firstErr, readErr)
}
