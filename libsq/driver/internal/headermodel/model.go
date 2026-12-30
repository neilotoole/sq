// Package headermodel tells how likely it is that the first row of a table is a
// header row, from how that row differs from the rows below it. It is a small
// model of 100 decision trees that was trained on CSV files from data.gov, where
// it's known which rows are headers. It runs in plain Go, without a network or
// any dependency, and is for the exclusive use of driver.DetectHeaderRow.
//
// It looks at things such as the length of values, their share of digits and
// capitals, and whether they repeat, and at how many of their words are among
// 1,000 that column names often have, such as "name" and "id". Those are mostly
// English, so it was also trained on tables of made-up words in other scripts.
//
// The file model.json comes from https://github.com/drluckyspin/sq-bench, which
// also describes how the model was trained and tested; see sq-model.md in its
// experiments directory. The features here must stay as they were in training.
package headermodel

import (
	_ "embed"
	"encoding/json"
	"math"
	"sync"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Evidence is what the rules of driver.DetectHeaderRow found in the sample. It
// is a feature of the model, so the values and their order must not change.
type Evidence int

const (
	// OtherKind means that a value in the first row is of another kind than the
	// values below it, and doesn't fit them.
	OtherKind Evidence = iota
	// SameKinds means that not every column is text, and that nothing in the
	// first row stands out.
	SameKinds
	// OddName means that every column is text, but that a value in the first row
	// is unusual for a name: it is blank, very long, or a number, for example.
	OddName
	// Repeats means that every column is text, but that a value in the first row
	// appears again in its column.
	Repeats
	// AllText means that every column is text, and that nothing speaks against a
	// header row.
	AllText

	numEvidence = 5
)

// IsAllText reports whether ev means that every column is text below the first
// row, so that there are no kinds to compare.
func (ev Evidence) IsAllText() bool {
	return ev == OddName || ev == Repeats || ev == AllText
}

// numFeatures is how many numbers the model looks at.
const numFeatures = numShape + numEvidence + numNames

//go:embed model.json
var modelJSON []byte

// model is a set of decision trees that each add a bit to the score.
type model struct {
	names map[string]bool

	// Names are the words that column names often have.
	Names []string `json:"names"`
	Trees [][]node `json:"trees"`
	Bias  float64  `json:"bias"`

	// Threshold is the lowest score for a header row.
	Threshold float64 `json:"threshold"`
}

// node is a leaf with a value if Left is 0. Otherwise the next node is Left if
// the feature is at most Limit, and Right if it's more.
type node struct {
	Feature int     `json:"f"`
	Limit   float64 `json:"t"`
	Left    int     `json:"l"`
	Right   int     `json:"r"`
	Value   float64 `json:"v"`
}

var load = sync.OnceValues(func() (*model, error) {
	m := &model{}
	if err := json.Unmarshal(modelJSON, m); err != nil {
		return nil, errz.Wrap(err, "header model")
	}
	m.names = make(map[string]bool, len(m.Names))
	for _, name := range m.Names {
		m.names[name] = true
	}
	return m, nil
})

// IsHeader reports whether the first of rows is likely to be a header row. There
// must be at least two rows, and the first must have a column.
func IsHeader(rows [][]string, ev Evidence) (bool, error) {
	m, err := load()
	if err != nil {
		return false, err
	}
	return m.score(rows, ev) >= m.Threshold, nil
}

// score returns how likely it is that the first row is a header row, from 0 to 1.
func (m *model) score(rows [][]string, ev Evidence) float64 {
	x := features(rows, ev, m.names)
	sum := m.Bias
	for _, tree := range m.Trees {
		n := tree[0]
		for n.Left != 0 {
			if float64(x[n.Feature]) <= n.Limit {
				n = tree[n.Left]
			} else {
				n = tree[n.Right]
			}
		}
		sum += n.Value
	}
	return 1 / (1 + math.Exp(-sum))
}
