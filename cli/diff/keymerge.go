// cli/diff/keymerge.go
package diff

import (
	"context"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// pkMergeKey reports whether md1 and md2 share a primary key that is eligible
// for key-aware row merging, and if so returns the PK column names in the
// order the merge uses.
//
// Eligibility: both tables must expose a non-empty primary key over the same
// set of column names, and every PK column must be integer-kind, not nullable,
// and have a name that survives the SLQ order_by round trip (see
// keyColEligible). Integer ordering is unambiguous across drivers, so the
// DB-side ORDER BY is guaranteed to agree with compareIntKey. A NULL key value
// can be neither ordered consistently across drivers nor compared as an
// integer, so a nullable PK column (which SQLite permits) is ineligible.
// Ineligible tables fall back to positional alignment.
//
// The key columns are matched by name, not by position: two tables declared
// with columns (a, b, val) and (b, a, val) and the same PRIMARY KEY (a, b) are
// eligible. The returned names follow md1's column order. Both queries are
// ordered by that one list, so the two record streams agree on key order. A
// key declared as PRIMARY KEY (a, b) on one side and PRIMARY KEY (b, a) on the
// other constrains the same set of columns, so it's eligible too.
func pkMergeKey(md1, md2 *metadata.Table) (pkColNames []string, ok bool) {
	pk1 := md1.PKCols()
	pk2 := md2.PKCols()
	if len(pk1) == 0 || len(pk1) != len(pk2) {
		return nil, false
	}

	pk2ByName := make(map[string]*metadata.Column, len(pk2))
	for _, c := range pk2 {
		pk2ByName[c.Name] = c
	}

	names := make([]string, len(pk1))
	for i, c1 := range pk1 {
		c2, found := pk2ByName[c1.Name]
		if !found || !keyColEligible(c1) || !keyColEligible(c2) {
			return nil, false
		}
		names[i] = c1.Name
	}
	return names, true
}

// keyColEligible reports whether c can be a key column for key-aware merging:
// it must be integer-kind and not nullable (see pkMergeKey), and its name must
// be non-empty and not contain `"` or `\`.
//
// The `"` and `\` restriction dates from before #1487, when the SLQ parser
// didn't unescape a quoted selector, so the merge's order_by named a column
// that doesn't exist and the rows arrived unsorted. The parser now decodes
// quoted selectors and slqQuotedSelector escapes the name, so the restriction
// can be dropped; that, with a test, is tracked in #1390. SQLite also permits
// an empty column name, but the SLQ parser rejects the empty selector `.""`,
// which would abort the diff.
func keyColEligible(c *metadata.Column) bool {
	return c != nil && c.Kind == kind.Int && !c.Nullable &&
		c.Name != "" && !strings.ContainsAny(c.Name, `"\`)
}

// pkColIndexes maps PK column names to their positions in a record described by
// recMeta, preserving the order of pkColNames. ok is false if any name is not
// found.
func pkColIndexes(recMeta record.Meta, pkColNames []string) (idxs []int, ok bool) {
	names := recMeta.Names()
	idxs = make([]int, len(pkColNames))
	for i, want := range pkColNames {
		found := -1
		for j, have := range names {
			if have == want {
				found = j
				break
			}
		}
		if found == -1 {
			return nil, false
		}
		idxs[i] = found
	}
	return idxs, true
}

// mergeRecordsByKey reads PK-ordered records from left and right and emits
// record.Pair values in key order. Each of left and right returns the next
// record of its side, which must be sorted ascending by the PK columns (the
// caller guarantees this via an ORDER BY query). A nil record signals that
// side is exhausted, and an error stops the merge and is returned. Each is
// passed whether the merge reads the other side too before it pairs another
// record.
//
// keyIdxs1 and keyIdxs2 are the PK column positions within a left and right
// record, respectively. They must have the same length (one entry per PK
// column, in pkColNames order) but may differ in values when the PK column
// occupies a different ordinal position in the two tables.
//
// For each step the lower-keyed record is emitted: equal keys produce a pair of
// both records (equal/changed decided by record.Equal inside NewPair); a
// left-only key produces (rec, nil) (removed); a right-only key produces
// (nil, rec) (added). emit is called once per pair; if it returns false the
// merge stops and returns nil. row is a monotonic counter used as the pair's
// nominal row index, matching the positional path's semantics.
func mergeRecordsByKey(ctx context.Context, left, right func(context.Context, bool) (record.Record, error),
	keyIdxs1, keyIdxs2 []int, emit func(rp record.Pair) bool,
) error {
	var (
		rec1, rec2   record.Record
		advance1     = true
		advance2     = true
		have1, have2 bool
		row          int
	)

	recv := func(next func(context.Context, bool) (record.Record, error), otherPending bool,
	) (record.Record, bool, error) {
		r, err := next(ctx, otherPending)
		return r, r != nil, err
	}

	for {
		if ctx.Err() != nil {
			return errz.Err(context.Cause(ctx))
		}

		var err error
		if advance1 {
			if rec1, have1, err = recv(left, advance2); err != nil {
				return err
			}
			advance1 = false
		}
		if advance2 {
			// The left side was read, if it needed to be, before this.
			if rec2, have2, err = recv(right, false); err != nil {
				return err
			}
			advance2 = false
		}

		var rp record.Pair
		switch {
		case !have1 && !have2:
			return nil // both exhausted
		case !have2:
			rp = record.NewPair(row, rec1, nil) // removed
			advance1 = true
		case !have1:
			rp = record.NewPair(row, nil, rec2) // added
			advance2 = true
		default:
			c, cmpErr := compareIntKey(rec1, rec2, keyIdxs1, keyIdxs2)
			if cmpErr != nil {
				return cmpErr
			}
			switch {
			case c == 0:
				rp = record.NewPair(row, rec1, rec2) // same or changed
				advance1 = true
				advance2 = true
			case c < 0:
				rp = record.NewPair(row, rec1, nil) // removed (left key is lower)
				advance1 = true
			default:
				rp = record.NewPair(row, nil, rec2) // added (right key is lower)
				advance2 = true
			}
		}

		row++
		if !emit(rp) {
			return nil
		}
	}
}

// compareIntKey returns -1, 0 or 1 comparing the integer PK tuples of rec1 and
// rec2 at the given column indexes. idxs1 indexes into rec1 and idxs2 indexes
// into rec2; they must have the same length (one entry per PK column). When the
// PK column sits at a different ordinal position in the two tables, idxs1[i]
// and idxs2[i] will differ. It returns an error if any keyed value is not an
// int64 (which should not happen for an integer-kind PK column, but is guarded
// so a surprising value triggers a clean error rather than a panic).
//
// The merge is only correct if these int64 values keep the equality and order
// the database sorted the rows by. There are two known exceptions, both for
// key values far outside the usual range; ordinary key values are unaffected:
//
//   - rqlite returns results as JSON, and gorqlite decodes every number as
//     float64, so an integer key beyond 2^53 loses precision. Two distinct keys
//     can then compare as equal, or the rows of a composite key arrive out of
//     order. This is accepted until gorqlite decodes numbers exactly, which is
//     planned upstream. See coerceFloat64 in drivers/rqlite.
//   - MySQL BIGINT UNSIGNED is decoded with a wrapping int64 conversion, so a
//     value of 2^63 or more compares as negative, out of the database's order.
//     Tracked in #1390.
//
// In either case the diff can report rows as changed, added or removed when
// they aren't.
func compareIntKey(rec1, rec2 record.Record, idxs1, idxs2 []int) (int, error) {
	for i, idx1 := range idxs1 {
		v1, ok := rec1[idx1].(int64)
		if !ok {
			return 0, errz.Errorf("diff: PK value at index %d in left record is %T, want int64", idx1, rec1[idx1])
		}
		idx2 := idxs2[i]
		v2, ok := rec2[idx2].(int64)
		if !ok {
			return 0, errz.Errorf("diff: PK value at index %d in right record is %T, want int64", idx2, rec2[idx2])
		}
		switch {
		case v1 < v2:
			return -1, nil
		case v1 > v2:
			return 1, nil
		}
	}
	return 0, nil
}

// dataQuery returns the SLQ query that the diff engine executes for one side of
// a table-data diff. With no orderCols it returns the bare table query. With
// orderCols it appends an ascending order_by on those columns, the key columns,
// so that the rows arrive sorted by key as the key-merge collation requires.
// See also orderedDataQuery.
func dataQuery(td source.Table, orderCols []string) string {
	return orderedDataQuery(td, ascTerms(orderCols))
}

// orderedDataQuery is like dataQuery, but each term of the order_by has its
// own direction. The positional path uses it with the terms from
// stableOrders, so that the rows arrive in a stable order.
func orderedDataQuery(td source.Table, terms []orderTerm) string {
	q := td.Handle + "." + stringz.EncodeStringLiteral(td.Name)
	if len(terms) == 0 {
		return q
	}

	sel := make([]string, len(terms))
	for i, term := range terms {
		sel[i] = slqQuotedSelector(term.col)
		if term.desc {
			sel[i] += "-"
		}
	}
	return q + " | order_by(" + strings.Join(sel, ", ") + ")"
}

// slqQuotedSelector returns a double-quoted SLQ selector for the given column
// name, suitable for use in order_by and similar SLQ expressions. Examples:
//
//	actor_id  ->  ."actor_id"
//	my id     ->  ."my id"
//	a.b       ->  ."a.b"
//	a"b       ->  ."a\"b"
//	a\b       ->  ."a\\b"
//
// The name is quoted with stringz.EncodeStringLiteral, so `"`, `\` and control
// characters are backslash-escaped, and the SLQ parser decodes them back to the
// original name.
func slqQuotedSelector(name string) string {
	return "." + stringz.EncodeStringLiteral(name)
}
