package clickhouse

import (
	"log/slog"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// buildLayout returns the layout of a ClickHouse table, from the values of
// its system.tables sorting_key, partition_key and engine_full columns, and
// its columns. It returns nil if the table has neither a sorting key nor a
// partition key, as is the case for views, and for engines such as Memory
// and Log.
//
// The sort order's positions come from sorting_key. It omits the direction
// of a descending key position (ORDER BY (a, b DESC)), so the directions come
// from the ORDER BY clause in engine_full, which keeps them. If that clause
// can't be matched to sorting_key position by position, and engine_full has
// no DESC keyword, then every position is ascending, and is reported so. If
// it does have one, or is empty, the directions are unknown: a warning is
// logged, and the sort order is left out of the layout, rather than reported
// with a guessed direction. A descending position needs the experimental
// allow_experimental_reverse_key setting, so a table with one is rare.
//
// ClickHouse assigns rows to partitions by the value of the partition key, so
// the partitioning method is [metadata.PartitionValue].
func buildLayout(log *slog.Logger, tblName, sortingKey, partitionKey, engineFull string,
	cols []*metadata.Column,
) *metadata.Layout {
	colNames := make([]string, len(cols))
	for i, col := range cols {
		colNames[i] = col.Name
	}

	var layout metadata.Layout

	if sortElems := splitKey(sortingKey, false); len(sortElems) > 0 {
		dirs := sortDirections(engineFull, sortElems)
		switch {
		case dirs != nil:
		case engineFull == "" || hasDescKeyword(engineFull):
			log.Warn("ClickHouse: cannot read the directions of the table's sorting key; omitting its sort order",
				lga.Table, tblName, "sorting_key", sortingKey, "engine_full", engineFull)
			sortElems = nil
		default:
			// No position is descending.
			dirs = make([]string, len(sortElems))
			for i := range dirs {
				dirs[i] = metadata.SortAsc
			}
		}
		for i, elem := range sortElems {
			layout.SortOrder = append(layout.SortOrder,
				&metadata.SortKeyPart{KeyPart: keyPart(elem, colNames), Direction: dirs[i]})
		}
	}

	if partElems := splitKey(partitionKey, true); len(partElems) > 0 {
		p := &metadata.Partitioning{Method: metadata.PartitionValue}
		for _, elem := range partElems {
			kp := keyPart(elem, colNames)
			p.Keys = append(p.Keys, &kp)
		}
		layout.Partitioning = p
	}

	if layout.SortOrder == nil && layout.Partitioning == nil {
		return nil
	}
	return &layout
}

// splitKey splits a ClickHouse key into its positions, which are separated by
// top-level commas. Parentheses that wrap a position whole are dropped, so
// that "(a + b)" gives "a + b", but a tuple-valued position, such as "(a, b)"
// or "tuple(a, b)", is kept whole. An empty key has no positions, and nil is
// returned. Malformed text also gives nil.
//
// If wrapped is true, the key is as written in the table's DDL, where a key
// of several positions is a tuple: "(a, s)" or "tuple(a, s)". The tuple's
// elements are then the positions, and "tuple()" has none. That's the form of
// partition_key, and of the ORDER BY clause in engine_full. ClickHouse 26.11
// keeps redundant parentheses around the whole key, as in "(tuple(a, s))" or
// "((a, s))", so those are dropped first. A tuple literal that is a single
// position isn't written that way: it's an element of an outer tuple, as in
// "tuple((a, s))", or, if it's the only position and is descending, it's
// followed by DESC, as in "(a, s) DESC". If wrapped is false, the key is
// already a list of positions, which is the form of sorting_key: ClickHouse
// reports ORDER BY (a, s) as "a, s", and so a sorting_key of "tuple(a, s)" is
// a single, tuple-valued position.
func splitKey(key string, wrapped bool) []string {
	key = strings.TrimSpace(key)
	if wrapped {
		key = unwrapKeyParens(key)
		if inner, ok := strings.CutPrefix(key, "tuple("); ok && wrapsWhole(key, len("tuple")) {
			key = strings.TrimSpace(inner[:len(inner)-1])
		} else if wrapsWhole(key, 0) {
			key = strings.TrimSpace(key[1 : len(key)-1])
		}
	}
	if key == "" {
		return nil
	}

	var elems []string
	for start := 0; ; {
		end := chExprEnd(key, start, true)
		if end < 0 {
			elems = append(elems, unwrapKeyParens(strings.TrimSpace(key[start:])))
			break
		}
		if key[end] != ',' {
			return nil // An unmatched closing bracket.
		}
		elems = append(elems, unwrapKeyParens(strings.TrimSpace(key[start:end])))
		start = end + 1
	}
	if slices.Contains(elems, "") {
		return nil
	}
	return elems
}

// wrapsWhole reports whether s[open] is an opening parenthesis whose matching
// closing parenthesis is the last byte of s.
func wrapsWhole(s string, open int) bool {
	if open >= len(s) || s[open] != '(' || s[len(s)-1] != ')' {
		return false
	}
	return chExprEnd(s, open+1, false) == len(s)-1
}

// unwrapKeyParens returns elem without the parentheses that wrap it whole, if
// they hold a single expression: "(a + b)" gives "a + b", but "(a, b)", a
// tuple, is returned as is.
func unwrapKeyParens(elem string) string {
	for wrapsWhole(elem, 0) {
		inner := strings.TrimSpace(elem[1 : len(elem)-1])
		if inner == "" || chExprEnd(inner, 0, true) >= 0 {
			// Empty, or a tuple (a top-level comma), or malformed.
			return elem
		}
		elem = inner
	}
	return elem
}

// sortDirections returns the direction of each of the sorting key's positions,
// sortElems, as the ORDER BY clause in engineFull gives them. It returns nil if
// the clause can't be found, or doesn't have the same positions as sortElems.
//
// Where the clause ends can be ambiguous: in "ORDER BY a + TTL DESC TTL ...",
// the first TTL is a column. Each possible end is tried, from the nearest, and
// the first clause that has the same positions as sortElems is used.
//
// A VersionedCollapsingMergeTree table is the exception: ClickHouse appends
// its version column to the sorting key, ascending, so sorting_key can have
// one position more than the clause. ClickHouse 26.11 appends it only when
// the clause doesn't already have it, and 25.8 always does: for
// ORDER BY (a, ver), 26.11 reports "a, ver", and 25.8 "a, ver, ver". That
// position is reported as ascending.
func sortDirections(engineFull string, sortElems []string) []string {
	for _, clause := range orderByClauses(engineFull) {
		if dirs := clauseDirections(clause, sortElems, isVersionedCollapsing(engineFull)); dirs != nil {
			return dirs
		}
	}
	return nil
}

// clauseDirections returns the direction of each of the sorting key's
// positions, sortElems, as clause, the text of an ORDER BY clause, gives them.
// It returns nil if clause doesn't have the same positions as sortElems. If
// versioned is true, the table is a VersionedCollapsingMergeTree, and
// sortElems may have one more position than clause, at the end: see
// sortDirections.
func clauseDirections(clause string, sortElems []string, versioned bool) []string {
	// A clause with more than one position, or with a descending position, is
	// a tuple, such as "(a, b)" or "tuple(a, b DESC)". A single ascending
	// position, such as "a", has no wrapper, and nor does a single descending
	// position, such as "a DESC". Splitting the clause with splitKey handles
	// all of these.
	elems := splitKey(clause, true)
	if elems == nil && !isEmptyTuple(clause) {
		// Malformed, such as a candidate that ends after a comma in a TTL
		// clause. Only an empty tuple has no positions.
		return nil
	}
	switch {
	case len(elems) == len(sortElems):
	case len(elems) == len(sortElems)-1 && versioned:
	default:
		return nil
	}

	dirs := make([]string, len(sortElems))
	dirs[len(dirs)-1] = metadata.SortAsc // Maybe the appended version column.
	for i, elem := range elems {
		dir, ok := elemDirection(elem, sortElems[i])
		if !ok {
			return nil
		}
		dirs[i] = dir
	}
	return dirs
}

// isEmptyTuple reports whether key, as written in DDL, is an empty tuple:
// "tuple()" or "()", in any redundant parentheses, such as "(tuple())".
func isEmptyTuple(key string) bool {
	key = unwrapKeyParens(strings.TrimSpace(key))
	return key == "tuple()" || key == "()"
}

// elemDirection returns the direction of elem, a position of an ORDER BY
// clause, and true, if elem is sortElem, the matching sorting_key position,
// with or without a direction keyword: "a" or "a ASC" is ascending, and
// "a DESC" is descending. It returns false if elem isn't sortElem.
//
// elem is first compared whole, because a column named DESC or ASC can end
// an expression: in "ORDER BY a + DESC", DESC is a column. Only one of elem,
// and elem without its last keyword, can equal sortElem, so the result isn't
// ambiguous.
func elemDirection(elem, sortElem string) (string, bool) {
	if unwrapKeyParens(elem) == sortElem {
		return metadata.SortAsc, true
	}
	if rest, ok := cutKeyword(elem, "DESC"); ok && unwrapKeyParens(rest) == sortElem {
		return metadata.SortDesc, true
	}
	if rest, ok := cutKeyword(elem, "ASC"); ok && unwrapKeyParens(rest) == sortElem {
		return metadata.SortAsc, true
	}
	return "", false
}

// isVersionedCollapsing reports whether engineFull is the definition of a
// VersionedCollapsingMergeTree table, such as
// "VersionedCollapsingMergeTree(sign, ver) ORDER BY ...", or of a variant of
// that engine, such as ReplicatedVersionedCollapsingMergeTree.
func isVersionedCollapsing(engineFull string) bool {
	engine, _, _ := strings.Cut(engineFull, "(")
	engine, _, _ = strings.Cut(engine, " ")
	return strings.HasSuffix(engine, "VersionedCollapsingMergeTree")
}

// hasDescKeyword reports whether engineFull has the keyword DESC outside
// quotes. It's conservative: a column named DESC, written unquoted, counts.
func hasDescKeyword(engineFull string) bool {
	isWordByte := func(ch byte) bool {
		return ch == '_' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
	}
	quoted := chQuotedMask(engineFull)
	for i := strings.Index(engineFull, "DESC"); i >= 0; {
		end := i + len("DESC")
		if !quoted[i] && (i == 0 || !isWordByte(engineFull[i-1])) &&
			(end == len(engineFull) || !isWordByte(engineFull[end])) {
			return true
		}
		next := strings.Index(engineFull[i+1:], "DESC")
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return false
}

// cutKeyword returns elem without its trailing keyword kw, such as DESC, and
// true, if elem ends with a space and then kw, and has text before that.
func cutKeyword(elem, kw string) (string, bool) {
	rest, ok := strings.CutSuffix(elem, " "+kw)
	if !ok {
		return elem, false
	}
	rest = strings.TrimSpace(rest)
	return rest, rest != ""
}

// clauseKeywords are the keywords that can end the ORDER BY clause in a
// ClickHouse engine_full value: those of the clauses that ClickHouse writes
// after it, in a fixed order. UNIQUE KEY is an experimental clause in
// ClickHouse 26.11. PRIMARY KEY, which ClickHouse writes before ORDER BY, and
// COMMENT, which it reports in system.tables.comment instead, are included
// anyway: a keyword that doesn't end the clause only adds a candidate that
// can't match.
var clauseKeywords = []string{"PRIMARY KEY", "UNIQUE KEY", "SAMPLE BY", "TTL", "SETTINGS", "COMMENT"}

// orderByClauses returns the possible texts of the ORDER BY clause in
// engineFull, the engine definition that system.tables reports, such as
// "MergeTree PARTITION BY toYYYYMM(ts) ORDER BY (a, b DESC) SETTINGS ...",
// from the shortest. It returns nil if there is no ORDER BY clause.
//
// The clause runs to the next clause, or to the end of engineFull. Clauses are
// found by their keywords, outside quotes and brackets, as ClickHouse writes
// them: upper case, with a space either side. But ClickHouse writes a column
// named like a keyword, such as TTL, unquoted, so a keyword might be part of
// the key: "ORDER BY a + TTL DESC TTL ...". Each keyword after ORDER BY is a
// possible end of the clause, and so is the end of engineFull. A keyword that
// comes straight after ORDER BY is the key, not the next clause, as in
// "ORDER BY TTL DESC".
func orderByClauses(engineFull string) []string {
	kws := keywordPositions(engineFull, append([]string{"ORDER BY"}, clauseKeywords...))
	start := -1
	var clauses []string
	for _, kw := range kws {
		switch {
		case start < 0 && kw.word == "ORDER BY":
			start = kw.pos + len(kw.word)
		case start >= 0 && kw.word != "ORDER BY":
			if clause := strings.TrimSpace(engineFull[start:kw.pos]); clause != "" {
				clauses = append(clauses, clause)
			}
		}
	}
	if start < 0 {
		return nil
	}
	if clause := strings.TrimSpace(engineFull[start:]); clause != "" {
		clauses = append(clauses, clause)
	}
	return clauses
}

// keywordPos is a keyword, found in text at position pos.
type keywordPos struct {
	word string
	pos  int
}

// keywordPositions returns where in s each of words occurs, in order of
// position, outside quotes and brackets, with a space before it, and a space
// or the end of s after it.
func keywordPositions(s string, words []string) []keywordPos {
	var found []keywordPos
	depth := 0
	chScan(s, 0, func(i int, ch byte) bool {
		switch ch {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ' ':
			if depth != 0 {
				break
			}
			for _, w := range words {
				end := i + 1 + len(w)
				if strings.HasPrefix(s[i+1:], w) && (end == len(s) || s[end] == ' ') {
					found = append(found, keywordPos{word: w, pos: i + 1})
				}
			}
		}
		return true
	})
	return found
}

// keyPart returns the key position for elem, a position of a ClickHouse key: a
// column, if elem is an identifier that names one of colNames, and otherwise
// an expression.
//
// A compound identifier, such as data.a, is a column if one of colNames is
// exactly that: ClickHouse stores the field a of a Nested column data as the
// column data.a, and writes it unquoted in a key. The field b of a Tuple
// column t, written t.b, isn't a column of its own, and is an expression.
func keyPart(elem string, colNames []string) metadata.KeyPart {
	if name, ok := parseIdent(elem); ok && slices.Contains(colNames, name) {
		return metadata.KeyPart{Column: name}
	}
	if isCompoundIdent(elem) && slices.Contains(colNames, elem) {
		return metadata.KeyPart{Column: elem}
	}
	return metadata.KeyPart{Expr: elem}
}

// isCompoundIdent reports whether s is two or more bare identifiers joined by
// dots, such as data.a.
func isCompoundIdent(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if name, ok := parseIdent(part); !ok || name != part {
			return false // Empty, quoted, or not an identifier.
		}
	}
	return true
}

// parseIdent returns the identifier that s is, and true, if s is exactly one
// ClickHouse identifier: a bare identifier, such as user_id, or a quoted one,
// such as `my col` or "my col". A quoted identifier is unescaped: ClickHouse
// escapes a quote or a backslash in it with a backslash (`we\`ird`), and
// writes control characters such as a tab as \t. A doubled quote character
// is unescaped too.
func parseIdent(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	q := s[0]
	if q != '`' && q != '"' {
		for i := range len(s) {
			ch := s[i]
			if ch == '_' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || i > 0 && ch >= '0' && ch <= '9' {
				continue
			}
			return "", false
		}
		return s, true
	}

	var sb strings.Builder
	for i := 1; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '\\' && i+1 < len(s):
			i++
			sb.WriteByte(unescapeByte(s[i]))
		case ch == q && i+1 < len(s) && s[i+1] == q:
			i++
			sb.WriteByte(q)
		case ch == q:
			if i != len(s)-1 {
				return "", false // Text after the closing quote.
			}
			return sb.String(), true
		default:
			sb.WriteByte(ch)
		}
	}
	return "", false // No closing quote.
}

// unescapeByte returns the byte that a backslash followed by ch stands for in
// a ClickHouse quoted identifier: \t is a tab, for example. Any other ch, such
// as a quote or a backslash, stands for itself.
func unescapeByte(ch byte) byte {
	switch ch {
	case 'a':
		return '\a'
	case 'b':
		return '\b'
	case 'f':
		return '\f'
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	case 'v':
		return '\v'
	case '0':
		return 0
	default:
		return ch
	}
}
