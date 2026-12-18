package kind

import (
	stdj "encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/uuidz"
)

// Widener checks the values of columns whose kinds were detected from a
// sample, such as the first rows of a file, against those kinds. A value that
// doesn't fit its column's kind, such as 1.5 in an Int column, means the column
// must widen to a kind that fits every value. Widener.Widened reports those
// columns, and the kind each should become, for the caller to alter once its
// values are inserted.
//
// The input is treated as a stream, which is read once: the values inserted
// before a column widens are not inserted again. So they keep any conversion
// to the sampled kind: a database stores "0001" in an int column as 1, which
// becomes "1" when the column widens to text.
//
// Nor are those values converted by the MungeFunc of the kind that the column
// widens to. So a column widens only to a kind that needs no MungeFunc: Int,
// Float, Decimal or Text. A column whose values are detected as Bool or a time
// kind only after the sample widens to Text instead.
//
// A column whose sample held only nulls or blanks is created as Text, but its
// kind is not yet decided: a later value such as 42 makes it an Int column.
//
// Check doesn't check the values of a column of a time kind: such a value is
// parsed by the column's MungeFunc, and the caller passes a value that the
// MungeFunc can't parse to Widener.Misfit, typically via Widener.Munge.
//
// The methods of a nil Widener do nothing. A Widener is not safe for
// concurrent use.
type Widener struct {
	kinds     []Kind
	detectors []*Detector

	// cands caches each detector's candidate kinds, so that checking a value
	// needn't look them up. An element is invalid after its detector samples
	// a value.
	cands []candidates

	// dirty is true for each column whose detector has sampled a value
	// passed to Check.
	dirty []bool
}

// NewWidener returns a Widener for columns whose kinds were detected by
// detectors. The kinds may differ from what the detectors report, for example
// where the caller has replaced Null with Text. Each detector must still hold
// the samples its kind was detected from: the Widener passes it each later
// value that would change it. The caller must not otherwise use the detectors
// after this call. A nil detector fixes its column's kind: the column's values
// aren't checked, and the column never widens.
func NewWidener(kinds []Kind, detectors []*Detector) *Widener {
	return &Widener{
		kinds:     kinds,
		detectors: detectors,
		cands:     make([]candidates, len(kinds)),
		dirty:     make([]bool, len(kinds)),
	}
}

// Check checks each value of rec against the column at the same index. It
// must be passed each value the same way the column's detector was, for
// example after the same conversion. A value beyond the last column is
// ignored.
func (w *Widener) Check(rec []any) {
	if w == nil {
		return
	}

	for i, v := range rec {
		if i >= len(w.kinds) || i >= len(w.detectors) {
			return
		}

		if w.widens(i) && !w.candidates(i).keeps(v) {
			w.sample(i, v)
		}
	}
}

// CheckStrings is Check for a record of string values, such as a CSV record.
func (w *Widener) CheckStrings(rec []string) {
	if w == nil {
		return
	}

	for i, s := range rec {
		if i >= len(w.kinds) || i >= len(w.detectors) {
			return
		}

		if w.widens(i) && !w.candidates(i).keepsStr(s) {
			w.sample(i, s)
		}
	}
}

// Misfit tells w that value v of column i doesn't fit the column's kind,
// typically because the column's MungeFunc can't parse it. The value must be
// passed the same way the column's detector was passed values.
//
// Misfit returns widened true if the column widens as a result (see Widened),
// in which case the caller inserts v as it is. Otherwise, it returns the
// column's MungeFunc as updated by v, if any: for example, a value of a time
// kind in another layout narrows the layouts to one that parses every value.
// The caller should munge v with that MungeFunc, and use it for later values
// of the column. If it is nil, or it also fails, the caller should report the
// error.
func (w *Widener) Misfit(i int, v any) (widened bool, mungeFn MungeFunc) {
	if w == nil || i >= len(w.kinds) || i >= len(w.detectors) || w.detectors[i] == nil {
		return false, nil
	}

	w.sample(i, v)
	k, fn, err := w.detectors[i].Detect()
	if err != nil {
		return false, nil
	}

	if WidenKind(w.kinds[i], k) != w.kinds[i] {
		return true, nil
	}

	if k != w.kinds[i] {
		// The detector's kind differs, but the column keeps its kind, so the
		// detector's MungeFunc doesn't apply.
		return false, nil
	}

	return false, fn
}

// Munge returns value v of column i, munged by fns[i], which must not be nil.
// The sample arg is v as the column's detector was passed values (see Check).
// If fns[i] fails, Munge passes sample to Misfit. If the column widens as a
// result, Munge returns v as it is, for the caller to insert. If Misfit
// returns an updated MungeFunc that munges v, Munge stores it in fns[i], for
// the column's later values, and returns the munged value. Otherwise, Munge
// returns the error of fns[i]. For a nil Widener, Munge returns the result of
// fns[i].
func (w *Widener) Munge(fns []MungeFunc, i int, v, sample any) (any, error) {
	mv, err := fns[i](v)
	if err == nil || w == nil {
		return mv, err
	}

	widened, fn := w.Misfit(i, sample)
	if widened {
		return v, nil
	}

	if fn != nil {
		if mv2, err2 := fn(v); err2 == nil {
			fns[i] = fn
			return mv2, nil
		}
	}

	return nil, err
}

// widens returns true if Check checks the values of column i. A column of a
// time kind is checked by its MungeFunc instead: see Misfit. A column without a
// detector keeps its kind, so it isn't checked.
func (w *Widener) widens(i int) bool {
	if w.detectors[i] == nil {
		return false
	}

	switch w.kinds[i] { //nolint:exhaustive
	case Time, Date, Datetime:
		return false
	default:
		return true
	}
}

// candidates returns the candidate kinds of column i's detector.
func (w *Widener) candidates(i int) *candidates {
	c := &w.cands[i]
	if !c.valid {
		*c = w.detectors[i].candidates()
	}
	return c
}

// sample samples v with column i's detector.
func (w *Widener) sample(i int, v any) {
	w.detectors[i].Sample(v)
	w.cands[i].valid = false
	w.dirty[i] = true
}

// Kind returns the kind of column i that w was created with. It returns
// Unknown if there is no such column.
func (w *Widener) Kind(i int) Kind {
	if w == nil || i < 0 || i >= len(w.kinds) {
		return Unknown
	}
	return w.kinds[i]
}

// Widened returns the index of each column that must widen to fit a value
// passed to Check or Misfit, and the kind that each of those columns should
// become.
func (w *Widener) Widened() (cols []int, kinds []Kind, err error) {
	if w == nil {
		return nil, nil, nil
	}

	for i, dirty := range w.dirty {
		if !dirty {
			continue
		}

		var k Kind
		if k, err = w.widenedKind(i); err != nil {
			return nil, nil, err
		}

		if k != w.kinds[i] {
			cols = append(cols, i)
			kinds = append(kinds, k)
		}
	}

	return cols, kinds, nil
}

// widenedKind returns the kind that column i should be, given every value
// its detector has sampled.
func (w *Widener) widenedKind(i int) (Kind, error) {
	k, _, err := w.detectors[i].Detect()
	if err != nil {
		return Unknown, err
	}

	return WidenKind(w.kinds[i], k), nil
}

// WidenKind returns the kind that a column of kind cur should become, once
// its values, including some inserted as cur, are detected as kind detected.
// The values inserted as cur are not converted by detected's MungeFunc, so a
// column widens only to Int, Float, Decimal or Text: if detected is Bool or a
// time kind, WidenKind returns Text, unless detected is cur. Null and Unknown
// are treated as Text, as an ingester creates a column of nulls as Text.
func WidenKind(cur, detected Kind) Kind {
	if detected == Null || detected == Unknown {
		detected = Text
	}

	if detected == cur {
		return cur
	}

	switch detected { //nolint:exhaustive
	case Int, Float, Decimal:
		return detected
	default:
		return Text
	}
}

// candidates is a snapshot of a Detector's state: the kinds it still
// considers, and the flags that affect what it detects.
type candidates struct {
	valid       bool
	dirty       bool
	foundString bool

	isInt, isDecimal, isFloat, isBool, isUUID bool

	// isTime is true if any of the time kinds is a candidate.
	isTime bool

	// n is the count of candidate kinds.
	n int
}

// candidates returns a snapshot of d's candidate kinds.
func (d *Detector) candidates() candidates {
	return candidates{
		valid:       true,
		dirty:       d.dirty,
		foundString: d.foundString,
		isInt:       d.has(Int),
		isDecimal:   d.has(Decimal),
		isFloat:     d.has(Float),
		isBool:      d.has(Bool),
		isUUID:      d.has(UUID),
		isTime:      d.has(Time) || d.has(Date) || d.has(Datetime),
		n:           len(d.kinds),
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
		return !c.isBool && !c.isTime
	case float32, float64:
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

	// An integer literal is also a valid decimal and float literal, so for the
	// common case, a column of integers, one parse covers three kinds.
	isInt := false
	if c.isInt || c.isDecimal || c.isFloat {
		_, err := strconv.ParseInt(s, 10, 64)
		isInt = err == nil
	}

	if c.isInt && !isInt {
		return false
	}

	if c.isDecimal && !isInt {
		if strings.ContainsAny(s, "eE") {
			return false
		}
		if !isDecimal(s) {
			return false
		}
	}

	if c.isFloat && !isInt {
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			return false
		}
	}

	if c.isBool {
		if _, err := stringz.ParseBool(s); err != nil {
			return false
		}
	}

	return true
}
