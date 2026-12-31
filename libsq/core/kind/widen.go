package kind

import (
	stdj "encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/uuidz"
)

// Change describes a column that must change kind before the current row
// can be inserted. Index is the zero-based index of the column.
type Change struct {
	Index int
	From  Kind
	To    Kind
}

// Widener checks each value after the ingest sample against its column's
// kind. It retains the sample's detectors so that a value that fits the
// column can still rule out another kind. For example, "2" fits an Int
// column sampled from "1", but rules out Bool for a later "yes".
//
// Call Munge for each field, then Changes before inserting the row.
// A Widener is not safe for concurrent use.
type Widener struct {
	kinds     []Kind
	detectors []*Detector
	changes   []Change

	// cands caches each detector's candidate kinds until it samples a value.
	cands []candidates
}

// NewWidener takes ownership of kinds and the detectors that sampled the
// columns. A column sampled from only blanks or nulls starts as Text but
// can still take the kind of its first non-blank value. A nil detector fixes
// its column's kind: the column's values aren't sampled, and it never widens.
func NewWidener(kinds []Kind, detectors []*Detector) *Widener {
	return &Widener{
		kinds:     kinds,
		detectors: detectors,
		cands:     make([]candidates, len(kinds)),
	}
}

// Munge checks value v of column i, updates fns[i] if necessary and applies
// it to v. The sample is v as passed to the detector, which may differ from
// the value to insert. A nil Widener just applies fns[i].
func (w *Widener) Munge(fns []MungeFunc, i int, v, sample any) (any, error) {
	if w != nil && i < len(w.detectors) && i < len(w.kinds) && w.detectors[i] != nil &&
		!w.candidates(i).keeps(sample) {
		// Parsing a time is the check. Only sample it again if it
		// needs a different layout or the column must become Text.
		if fn := fns[i]; fn != nil && w.cands[i].isTime {
			if mv, err := fn(v); err == nil {
				return mv, nil
			}
		}

		d := w.detectors[i]
		d.Sample(sample)
		w.cands[i].valid = false
		k, fn, err := d.Detect()
		if err != nil {
			return nil, err
		}

		k = IngestKind(k)
		if k != w.kinds[i] {
			w.changes = append(w.changes, Change{Index: i, From: w.kinds[i], To: k})
			w.kinds[i] = k
		}

		// Even if the kind didn't change, the layout may have narrowed,
		// or a Bool column may have just seen its first string.
		fns[i] = fn
	}

	if fns[i] == nil {
		if w != nil && i < len(w.kinds) && w.kinds[i] == Text {
			return IngestText(v), nil
		}
		return v, nil
	}
	return fns[i](v)
}

// candidates returns the candidate kinds of column i's detector.
func (w *Widener) candidates(i int) *candidates {
	c := &w.cands[i]
	if !c.valid {
		*c = w.detectors[i].candidates()
	}
	return c
}

// Kind returns the current kind of column i.
func (w *Widener) Kind(i int) Kind {
	return w.kinds[i]
}

// Changes returns the changes since the last call and clears the list.
func (w *Widener) Changes() []Change {
	if w == nil {
		return nil
	}
	changes := w.changes
	w.changes = nil
	return changes
}

// IngestText converts JSON numbers to strings for text columns. Some
// drivers reject numeric arguments for text, and others reformat them.
func IngestText(v any) any {
	switch n := v.(type) {
	case int64:
		return strconv.FormatInt(n, 10)
	case float64:
		return FormatIngestFloat(n)
	default:
		return v
	}
}

// FormatIngestFloat renders a float in a text column, both on insert
// and when widening a numeric column. Use the shortest decimal that
// round-trips, with exponent notation for very large or tiny values.
func FormatIngestFloat(f float64) string {
	if f == 0 {
		return "0"
	}
	if a := math.Abs(f); a >= 1e21 || a < 1e-6 {
		return strconv.FormatFloat(f, 'e', -1, 64)
	}
	return stringz.FormatFloat(f)
}

// IngestKind returns the column kind for a detector result. A column with
// no known kind is created as Text.
func IngestKind(k Kind) Kind {
	if k == Null || k == Unknown {
		return Text
	}
	return k
}

// candidates is a snapshot of a Detector's state: the kinds it still
// considers, and the flags that affect what it detects.
type candidates struct {
	exactDecimal bool
	valid        bool
	dirty        bool
	foundString  bool
	hasBoolMunge bool

	isInt, isDecimal, isFloat, isBool, isUUID bool

	// isTime is true if any of the time kinds is a candidate.
	isTime bool

	// n is the count of candidate kinds.
	n int
}

// candidates returns a snapshot of d's candidate kinds.
func (d *Detector) candidates() candidates {
	return candidates{
		exactDecimal: d.decimalRange != (DecimalRange{}),
		valid:        true,
		dirty:        d.dirty,
		foundString:  d.foundString,
		hasBoolMunge: d.mungeFns[Bool] != nil,
		isInt:        d.has(Int),
		isDecimal:    d.has(Decimal),
		isFloat:      d.has(Float),
		isBool:       d.has(Bool),
		isUUID:       d.has(UUID),
		isTime:       d.has(Time) || d.has(Date) || d.has(Datetime),
		n:            len(d.kinds),
	}
}

// keeps returns true if sampling v would leave the detector unchanged, so that
// it need not sample v. Sampling only ever rules out candidate kinds, so a
// value that rules out none of them can be skipped without changing what the
// detector detects, now or after later samples. It is a cheaper check than
// Sample, so that every value of a large source can be checked. It may return
// false for a value that would leave the detector unchanged, in which case the
// caller samples the value.
func (c *candidates) keeps(v any) bool {
	if v == nil {
		return true
	}

	if !c.dirty {
		// Any non-nil value marks the detector as dirty, which changes what
		// it detects.
		return false
	}

	// For a non-string value, Sample retains only the kinds that the value's
	// type can be, so the value keeps the detector unchanged if the detector
	// has no other candidates. No such value can be a UUID.
	if c.isUUID {
		if _, ok := v.(string); !ok {
			return false
		}
	}

	switch v := v.(type) {
	case string:
		return c.keepsStr(v)
	case int, int8, int16, int32, int64:
		if c.isDecimal && c.exactDecimal {
			return false
		}
		return !c.isBool && !c.isTime && (!c.isFloat || intFitsFloat(v))
	case float32, float64:
		if c.isDecimal && c.exactDecimal {
			return false
		}
		return !c.isInt && !c.isBool && !c.isTime
	case decimal.Decimal:
		return !c.isInt && !c.isFloat && !c.isBool && !c.isTime
	case bool:
		return !c.isInt && !c.isDecimal && !c.isFloat && !c.isTime
	case time.Time:
		return !c.isInt && !c.isDecimal && !c.isFloat && !c.isBool
	case stdj.Number:
		return c.foundString && !c.isInt && !c.isFloat && !c.isBool && !c.isTime
	default:
		return c.n == 0
	}
}

// keepsStr is keeps for a string value. It checks s against each candidate
// kind, as Detector.doSampleString does.
func (c *candidates) keepsStr(s string) bool {
	if !c.dirty || !c.foundString {
		// Sampling s would mark the detector as dirty, or note that it found
		// a string, either of which changes what it detects.
		return false
	}

	if s == "" {
		// Sample ignores an empty string, apart from noting that it was a
		// string.
		return true
	}

	if c.isTime {
		// Checking a time kind costs as much as sampling.
		return false
	}

	if c.isUUID && !uuidz.Valid(s) {
		return false
	}

	if (c.isInt || c.isDecimal || c.isFloat) && !isPlainNumber(s) {
		return false
	}

	// One parse covers all three numeric kinds for an integer that also
	// fits in a float.
	isInt := false
	if c.isInt || c.isDecimal || c.isFloat {
		n, err := strconv.ParseInt(s, 10, 64)
		isInt = err == nil
		if isInt && c.isFloat && !intFitsFloat(n) {
			return false
		}
	}

	if c.isInt && !isInt {
		return false
	}

	if c.isDecimal && c.exactDecimal {
		return false
	}
	if (c.isDecimal || c.isFloat) && !isInt {
		hasExponent := strings.ContainsAny(s, "eE")
		if c.isDecimal && hasExponent {
			return false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || !floatPreservesNumber(s, f, !hasExponent && !c.exactDecimal) {
			return false
		}
	}

	if c.isBool {
		if !c.hasBoolMunge {
			// Sampling a native bool and an empty string sets foundString,
			// but the first non-empty string supplies the Bool munge func.
			return false
		}
		if _, err := stringz.ParseBool(s); err != nil {
			return false
		}
	}

	return true
}
