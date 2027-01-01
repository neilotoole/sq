package main

import (
	"bufio"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"flag"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/internal/headerdetect"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// sharedFeatures is how many of the features don't depend on the list of names.
const sharedFeatures = headerdetect.NumFeatures - headerdetect.NumNameFeatures

// trainCase is a table that a model can be trained on.
type trainCase struct {
	ID       string `json:"id"`
	Group    string `json:"group"`
	Copy     string `json:"copy"`
	View     string `json:"view"`
	Rule     string `json:"rule"`
	features []float32
	Limit    int  `json:"limit"`
	Rows     int  `json:"rows"`
	Header   bool `json:"header"` // Whether the first row is a header.
	Rules    bool `json:"rules"`  // The answer of the rule, unless Rule is "model".
	Title    bool `json:"title,omitempty"`
}

// featuresCmd writes a JSON line per case to OUT, and its features to OUT.f32:
// the ones that don't depend on names, then NumNameFeatures per list of names.
func featuresCmd(fs *flag.FlagSet, args []string) error {
	names := fs.String("names", "", "comma-separated files with words that column names often have")
	limitList := fs.String("limits", "256", "comma-separated numbers of rows to cut every copy to")
	language := fs.String("disguise", "", "replace all words with made-up ones: latin, arabic or han")
	if err := fs.Parse(args); err != nil {
		return errz.Err(err)
	}
	if fs.NArg() != 2 || *names == "" {
		return errz.New("features: need -names, SAMPLES and OUT")
	}

	var lists []map[string]bool
	for _, path := range strings.Split(*names, ",") {
		data, err := os.ReadFile(path)
		if err != nil {
			return errz.Err(err)
		}
		list := map[string]bool{}
		for _, word := range strings.Fields(string(data)) {
			list[word] = true
		}
		lists = append(lists, list)
	}
	limits, err := parseLimits(*limitList)
	if err != nil {
		return err
	}

	out, err := create(fs.Arg(1))
	if err != nil {
		return err
	}
	defer out.f.Close()
	vectors, err := create(fs.Arg(1) + ".f32")
	if err != nil {
		return err
	}
	defer vectors.f.Close()
	enc := json.NewEncoder(out)

	msg := "Computing features"
	if *language != "" {
		msg += ", made-up " + *language
	}
	err = forEachSample(msg, fs.Arg(0), func(s *sample) ([]trainCase, error) {
		return casesOf(s, *language, limits, lists)
	}, func(cases []trainCase) error {
		for _, c := range cases {
			if encErr := enc.Encode(c); encErr != nil {
				return errz.Err(encErr)
			}
			if writeErr := binary.Write(vectors, binary.LittleEndian, c.features); writeErr != nil {
				return errz.Err(writeErr)
			}
		}
		return nil
	})
	return errz.Combine(err, out.close(), vectors.close())
}

// casesOf returns the cases of s that have at least two rows and a first row.
func casesOf(s *sample, language string, limits []int, lists []map[string]bool) ([]trainCase, error) {
	copies, err := copiesOf(s, language)
	if err != nil {
		return nil, err
	}
	tables, err := tablesOf(copies, limits)
	if err != nil {
		return nil, err
	}
	var out []trainCase
	for _, t := range tables {
		if t.unread {
			continue
		}
		a, err := headerdetect.Analyze(t.rows)
		if err != nil {
			return nil, err
		}
		if a.Rule == headerdetect.RuleTooShort {
			continue
		}
		c := trainCase{
			ID: s.ID, Group: s.Group, Copy: t.copy.name, View: t.view, Rule: string(a.Rule),
			Limit: t.limit, Rows: len(t.rows), Header: t.copy.header, Rules: a.Header, Title: t.title,
		}
		c.features = headerdetect.Features(t.rows, a.Evidence, lists[0])[:sharedFeatures]
		for _, list := range lists {
			c.features = append(c.features, headerdetect.NameFeatures(t.rows, list)...)
		}
		out = append(out, c)
	}
	return out, nil
}

// wordsCmd writes a JSON line per sample with its group, the words in its first
// row, and the words in the three rows below that.
func wordsCmd(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return errz.Err(err)
	}
	if fs.NArg() != 2 {
		return errz.New("words: need SAMPLES and OUT")
	}
	out, err := create(fs.Arg(1))
	if err != nil {
		return err
	}
	defer out.f.Close()
	enc := json.NewEncoder(out)

	type words struct {
		Group  string   `json:"group"`
		Header []string `json:"header"`
		Below  []string `json:"below"`
	}
	err = forEachSample("Reading the column names", fs.Arg(0), func(s *sample) (words, error) {
		cr := csv.NewReader(strings.NewReader(s.Text))
		cr.FieldsPerRecord, cr.LazyQuotes = -1, true
		var rows [][]string
		for len(rows) < 4 {
			row, readErr := cr.Read()
			if readErr != nil {
				break // The end, or else use the rows that could be read.
			}
			rows = append(rows, row)
		}
		if len(rows) < 2 || s.Label == "data" {
			return words{}, nil
		}
		below := map[string]bool{}
		for _, row := range rows[1:] {
			addWords(below, row[:min(len(row), 40)])
		}
		header := map[string]bool{}
		addWords(header, rows[0])
		return words{s.Group, slices.Sorted(maps.Keys(header)), slices.Sorted(maps.Keys(below))}, nil
	}, func(w words) error {
		if w.Header == nil && w.Below == nil {
			return nil
		}
		return errz.Err(enc.Encode(w))
	})
	return errz.Combine(err, out.close())
}

// addWords adds the words in the values to set, from up to 100 characters each.
func addWords(set map[string]bool, values []string) {
	for _, v := range values {
		v = strings.TrimSpace(v)
		if r := []rune(v); len(r) > 100 {
			v = string(r[:100])
		}
		for _, word := range headerdetect.NameParts(v) {
			set[word] = true
		}
	}
}

// scoresCmd writes the score that a model gives to each case that it decides, so
// that training can check that sq computes the same scores as it does.
func scoresCmd(fs *flag.FlagSet, args []string) error {
	path := fs.String("model", "", "model file")
	limitList := fs.String("limits", "256", "comma-separated numbers of rows to cut every copy to")
	first := fs.Int("first", 600, "how many samples to score")
	if err := fs.Parse(args); err != nil {
		return errz.Err(err)
	}
	if fs.NArg() != 2 || *path == "" {
		return errz.New("scores: need -model, SAMPLES and OUT")
	}
	model, err := loadModel(*path)
	if err != nil {
		return err
	}
	limits, err := parseLimits(*limitList)
	if err != nil {
		return err
	}
	out, err := create(fs.Arg(1))
	if err != nil {
		return err
	}
	defer out.f.Close()
	enc := json.NewEncoder(out)

	type score struct {
		ID    string  `json:"id"`
		View  string  `json:"view"`
		Copy  string  `json:"copy"`
		Limit int     `json:"limit"`
		Score float64 `json:"score"`
	}
	var n int
	err = forEachSample("Checking the scores", fs.Arg(0), func(s *sample) ([]score, error) {
		copies, copyErr := copiesOf(s, "")
		if copyErr != nil {
			return nil, copyErr
		}
		tables, tableErr := tablesOf(copies, limits)
		if tableErr != nil {
			return nil, tableErr
		}
		var scores []score
		for _, t := range tables {
			a, ruleErr := headerdetect.Analyze(t.rows)
			if ruleErr != nil {
				return nil, ruleErr
			}
			if t.unread || a.Rule != headerdetect.RuleModel {
				continue
			}
			scores = append(scores, score{s.ID, t.view, t.copy.name, t.limit, model.Score(t.rows, a.Evidence)})
		}
		return scores, nil
	}, func(scores []score) error {
		if n++; n > *first {
			return nil
		}
		for _, s := range scores {
			if encErr := enc.Encode(s); encErr != nil {
				return errz.Err(encErr)
			}
		}
		return nil
	})
	return errz.Combine(err, out.close())
}

func loadModel(path string) (*headerdetect.Model, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errz.Err(err)
	}
	return headerdetect.ParseModel(data)
}

func parseLimits(s string) ([]int, error) {
	var limits []int
	for _, v := range strings.Split(s, ",") {
		n, err := strconv.Atoi(v)
		if err != nil || n < 2 {
			return nil, errz.Errorf("-limits: %q isn't a number of rows", v)
		}
		limits = append(limits, min(n, maxRows))
	}
	return limits, nil
}

type file struct {
	*bufio.Writer
	f *os.File
}

func create(path string) (*file, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, errz.Err(err)
	}
	return &file{bufio.NewWriterSize(f, 1<<20), f}, nil
}

func (w *file) close() error { return errz.Err(w.Flush()) }
