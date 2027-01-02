package headerdetect

import (
	_ "embed"
	"encoding/json"
	"math"
	"sync"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Evidence is what the rules of Detect found in the sample. It is a feature of
// the model, so the values and their order must not change.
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

// NumFeatures is how many numbers the model looks at. The last NumNameFeatures
// of them are those of NameFeatures.
const NumFeatures = numShape + numEvidence + NumNameFeatures

//go:embed model.json
var modelJSON []byte

// Model is a set of decision trees that each add a bit to the score.
type Model struct {
	names map[string]bool

	// Names are the words that column names often have.
	Names []string `json:"names"`
	// Trees are the decision trees. The first node of each is its root.
	Trees [][]Node `json:"trees"`
	// Bias is the score before any tree adds to it, as log odds.
	Bias float64 `json:"bias"`
	// Threshold is the lowest score for a header row, from 0 to 1.
	Threshold float64 `json:"threshold"`
}

// Node is a node of a decision tree. It's a leaf with a Value if Left is 0.
// Otherwise the next node is Left if the feature is at most Limit, and Right if
// it's more.
type Node struct {
	Feature int     `json:"f"`
	Limit   float64 `json:"t"`
	Left    int     `json:"l"`
	Right   int     `json:"r"`
	Value   float64 `json:"v"`
}

// ParseModel reads a model in the format of model.json. It's an error if Score
// couldn't use the model, such as if it was trained with other features.
func ParseModel(data []byte) (*Model, error) {
	m := &Model{}
	if err := json.Unmarshal(data, m); err != nil {
		return nil, errz.Wrap(err, "header model")
	}
	if len(m.Trees) == 0 || m.Threshold <= 0 || m.Threshold >= 1 {
		return nil, errz.New("header model: there are no trees, or the threshold isn't between 0 and 1")
	}
	for i, tree := range m.Trees {
		if err := checkTree(tree); err != nil {
			return nil, errz.Wrapf(err, "header model: tree %d", i)
		}
	}
	m.names = make(map[string]bool, len(m.Names))
	for _, name := range m.Names {
		m.names[name] = true
	}
	return m, nil
}

// checkTree returns an error unless every path through tree ends at a leaf.
func checkTree(tree []Node) error {
	if len(tree) == 0 {
		return errz.New("has no nodes")
	}
	for i, n := range tree {
		switch {
		case n.Left == 0 && n.Right == 0:
		case min(n.Left, n.Right) <= i || max(n.Left, n.Right) >= len(tree):
			return errz.Errorf("node %d: the next nodes, %d and %d, don't come after it", i, n.Left, n.Right)
		case n.Feature < 0 || n.Feature >= NumFeatures:
			return errz.Errorf("node %d: there's no feature %d", i, n.Feature)
		}
	}
	return nil
}

// Default returns the model that is built into sq. Don't change it.
var Default = sync.OnceValues(func() (*Model, error) { return ParseModel(modelJSON) })

// Score returns how likely it is that the first of rows is a header row, from 0
// to 1. The evidence is that of Analyze. There must be at least two rows, and the
// first must have a column.
func (m *Model) Score(rows [][]string, ev Evidence) float64 {
	x := Features(rows, ev, m.names)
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
