package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/neilotoole/sq/internal/headerdetect"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// groups are what eval reports, in order. Each is measured on the copies of the
// files with their own words, except for those with a language.
var groups = []struct {
	name     string
	view     string
	language string
	limit    int
}{
	{"Whole files", "all", "", 256},
	{"Cut to 2 rows", "all", "", 2},
	{"Cut to 3 rows", "all", "", 3},
	{"Cut to 6 rows", "all", "", 6},
	{"Text columns only", "text", "", 256},
	{"Text columns only, cut to 3 rows", "text", "", 3},
	{"Made-up Latin words", "all", "latin", 256},
	{"Made-up Arabic words", "all", "arabic", 256},
	{"Made-up Chinese words", "all", "han", 256},
}

// count is the errors of one model in one group.
type count struct {
	Headers int `json:"headers"` // Tables with a header row.
	Missed  int `json:"missed"`  // Of those, how many the model calls data.
	Data    int `json:"data"`    // Tables without a header row.
	Read    int `json:"read"`    // Of those, how many the model calls a header.
}

func (c *count) add(other count) {
	c.Headers += other.Headers
	c.Missed += other.Missed
	c.Data += other.Data
	c.Read += other.Read
}

// results are the counts per test set, group and model.
type results map[string]map[string]map[string]*count

// evalCmd counts the errors of each model on each test set. Rules are those of
// this checkout for every model, so to compare a change to the rules, save the
// results before it with -save, and add them after it with -with.
func evalCmd(fs *flag.FlagSet, args []string, out io.Writer) error {
	var models modelFlags
	fs.Var(&models, "model", "NAME=PATH of a model; may be repeated")
	save := fs.String("save", "", "write the counts to this file")
	with := fs.String("with", "", "also show the counts of a file that -save wrote, as NAME=PATH")
	if err := fs.Parse(args); err != nil {
		return errz.Err(err)
	}
	if fs.NArg() == 0 || len(models) == 0 {
		return errz.New("eval: need -model NAME=PATH and at least one file of test samples")
	}

	res, names := results{}, []string{}
	var sets []string
	if *with != "" {
		label, path, ok := strings.Cut(*with, "=")
		if !ok {
			return errz.Errorf("eval: -with wants NAME=PATH, not %q", *with)
		}
		if err := readSaved(res, label, path); err != nil {
			return err
		}
		names = append(names, label)
	}
	for _, m := range models {
		names = append(names, m.name)
	}

	for _, path := range fs.Args() {
		set := strings.TrimSuffix(filepath.Base(path), ".jsonl.gz")
		sets = append(sets, set)
		if res[set] == nil {
			res[set] = map[string]map[string]*count{}
		}
		for _, language := range []string{"", "latin", "arabic", "han"} {
			if err := evalSet(res[set], path, language, models); err != nil {
				return err
			}
		}
	}

	report(out, res, sets, names)
	if *save == "" {
		return nil
	}
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return errz.Err(err)
	}
	return errz.Err(os.WriteFile(*save, append(data, '\n'), 0o600))
}

// vote is what the models say about the two copies of a file, in one group.
type vote struct {
	group  string
	counts []count // One per model.
}

// evalSet adds the counts of the groups of one language to res.
func evalSet(res map[string]map[string]*count, path, language string, models modelFlags) error {
	limits := []int{maxRows}
	if language == "" {
		limits = []int{2, 3, 6, maxRows}
	}
	return forEachSample(path, func(s *sample) ([]vote, error) {
		return votesOf(s, language, limits, models)
	}, func(votes []vote) error {
		for _, v := range votes {
			if res[v.group] == nil {
				res[v.group] = map[string]*count{}
			}
			for m, model := range models {
				if res[v.group][model.name] == nil {
					res[v.group][model.name] = &count{}
				}
				res[v.group][model.name].add(v.counts[m])
			}
		}
		return nil
	})
}

// votesOf returns the counts of s in each group of the language. A file counts in
// a group only if both of its copies can be read, and, when cut to a few rows,
// both have that many.
func votesOf(s *sample, language string, limits []int, models modelFlags) ([]vote, error) {
	copies, err := copiesOf(s, language)
	if err != nil {
		return nil, err
	}
	tables, err := tablesOf(copies, limits)
	if err != nil {
		return nil, err
	}

	var votes []vote
	for i := 0; i+1 < len(tables); i += 2 {
		pair := tables[i : i+2]
		if pair[0].unread || pair[1].unread || pair[0].title {
			continue
		}
		limit := pair[0].limit
		if limit != maxRows && (len(pair[0].rows) != limit || len(pair[1].rows) != limit) {
			continue
		}
		for _, g := range groups {
			if g.language != language || g.view != pair[0].view || g.limit != limit {
				continue
			}
			counts, err := countPair(pair, models)
			if err != nil {
				return nil, err
			}
			votes = append(votes, vote{group: g.name, counts: counts})
		}
	}
	return votes, nil
}

// countPair counts the errors of each model on the two copies of a file.
func countPair(pair []table, models modelFlags) ([]count, error) {
	counts := make([]count, len(models))
	for _, t := range pair {
		a, err := headerdetect.Analyze(t.rows)
		if err != nil {
			return nil, err
		}
		for m, model := range models {
			got := a.Header
			if a.Rule == headerdetect.RuleModel {
				got = model.model.Score(t.rows, a.Evidence) >= model.model.Threshold
			}
			c := &counts[m]
			if t.copy.header {
				c.Headers++
				if !got {
					c.Missed++
				}
			} else {
				c.Data++
				if got {
					c.Read++
				}
			}
		}
	}
	return counts, nil
}

// report writes a Markdown table per test set, ready for a pull request.
func report(w io.Writer, res results, sets, names []string) {
	for _, set := range sets {
		fmt.Fprintf(w, "\n### %s\n\n| Test |", set)
		for _, name := range names {
			fmt.Fprintf(w, " %s: errors | headers missed | data read as header |", name)
		}
		fmt.Fprintf(w, "\n| --- |%s\n", strings.Repeat(" ---: | ---: | ---: |", len(names)))
		for _, g := range groups {
			counts := res[set][g.name]
			if counts == nil {
				continue
			}
			fmt.Fprintf(w, "| %s |", g.name)
			for _, name := range names {
				c := counts[name]
				if c == nil {
					fmt.Fprint(w, " | | |")
					continue
				}
				fmt.Fprintf(w, " %d | %d of %d | %d of %d |", c.Missed+c.Read, c.Missed, c.Headers, c.Read, c.Data)
			}
			fmt.Fprintln(w)
		}
	}
}

// readSaved adds the counts of the first model in a saved file to res, as name.
// If the file has a model of that name, it takes that one.
func readSaved(res results, name, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return errz.Err(err)
	}
	var saved results
	if err = json.Unmarshal(data, &saved); err != nil {
		return errz.Wrap(err, path)
	}
	for set, byGroup := range saved {
		res[set] = map[string]map[string]*count{}
		for group, byModel := range byGroup {
			c := byModel[name]
			if c == nil && len(byModel) == 1 {
				for _, only := range byModel {
					c = only
				}
			}
			if c == nil {
				return errz.Errorf("%s: has no model %q", path, name)
			}
			res[set][group] = map[string]*count{name: c}
		}
	}
	return nil
}

type namedModel struct {
	model *headerdetect.Model
	name  string
}

// modelFlags collects the -model flags.
type modelFlags []namedModel

func (f *modelFlags) String() string { return "" }

func (f *modelFlags) Set(s string) error {
	name, path, ok := strings.Cut(s, "=")
	if !ok {
		return errz.Errorf("want NAME=PATH, not %q", s)
	}
	m, err := loadModel(path)
	if err != nil {
		return err
	}
	*f = append(*f, namedModel{model: m, name: name})
	return nil
}
