package headerdetect

import (
	"bytes"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// maxColumns is how many columns the model looks at. The rest is ignored.
	maxColumns = 40
	// maxValueLen is how many bytes of a value the model looks at.
	maxValueLen = 200

	numRowShape = 12
	numFit      = 14
	numShape    = 2*numRowShape + numFit

	// NumNameFeatures is how many numbers NameFeatures returns for each list of names.
	NumNameFeatures = 4
)

// Features returns what the model looks at: the shape of the first row, how
// that differs from the average of a few rows below it, how each value in the
// first row fits its column, the evidence that the rules found, and how much of
// the first row is in names. There must be at least two rows, and the first
// must have a column.
func Features(rows [][]string, ev Evidence, names map[string]bool) []float32 {
	rows = trim(rows)
	width := len(rows[0])
	first := rowShape(rows[0], width)
	diff := slices.Clone(first)
	some := someBelow(rows)
	for _, row := range some {
		for i, v := range rowShape(row, width) {
			diff[i] -= v / float32(len(some))
		}
	}

	x := make([]float32, 0, NumFeatures)
	x = append(x, first...)
	x = append(x, diff...)
	x = append(x, columnFit(rows)...)
	x = append(x, make([]float32, numEvidence)...)
	x[numShape+int(ev)] = 1
	return append(x, nameFit(rows[0], some, names)...)
}

// trim returns a copy of rows without the space around values, that is cut to
// maxColumns columns and to maxValueLen bytes per value, and is valid UTF-8.
// That limits the time that wide tables and long values, such as the outlines of
// a map, take.
func trim(rows [][]string) [][]string {
	columns := pickColumns(rows)
	out := make([][]string, len(rows))
	for i, row := range rows {
		out[i] = make([]string, 0, min(len(row), maxColumns))
		for _, c := range columns {
			if c >= len(row) {
				break // The rest of columns is past the end of the row too.
			}
			v := strings.TrimSpace(row[c])
			if len(v) > maxValueLen {
				v = v[:maxValueLen]
			}
			if !utf8.ValidString(v) {
				v = strings.ToValidUTF8(v, "")
			}
			out[i] = append(out[i], v)
		}
	}
	return out
}

// pickColumns returns which columns the model looks at, at most maxColumns of
// them, in their order. If the first row is wider than that, columns where a
// name is above a number come first, as those say the most, and then columns
// that aren't blank.
func pickColumns(rows [][]string) []int {
	if len(rows) == 0 || len(rows[0]) <= maxColumns {
		columns := make([]int, maxColumns)
		for c := range columns {
			columns[c] = c
		}
		return columns
	}
	some := someBelow(rows)
	var ranked [3][]int
	for c, v := range rows[0] {
		filled, number := strings.TrimSpace(v) != "", false
		for _, row := range some {
			if c < len(row) && strings.TrimSpace(row[c]) != "" {
				filled = true
				number = number || isNumber(row[c])
			}
		}
		rank := 2
		switch {
		case number && strings.TrimSpace(v) != "" && !isNumber(v):
			rank = 0
		case filled:
			rank = 1
		}
		ranked[rank] = append(ranked[rank], c)
	}
	columns := slices.Concat(ranked[0], ranked[1], ranked[2])[:maxColumns]
	slices.Sort(columns)
	return columns
}

// isNumber reports whether s is a number, which may be written such as "$5" or
// "23,045".
func isNumber(s string) bool {
	n, err := strconv.ParseFloat(plainNumber(strings.TrimSpace(s)), 64)
	return err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

// someBelow returns a few rows that stand for all those below the first: the
// next three, and two from the middle.
func someBelow(rows [][]string) [][]string {
	below := rows[1:]
	some := slices.Clone(below[:min(3, len(below))])
	if len(below) > 6 {
		some = append(some, below[len(below)/2], below[len(below)/2+1])
	}
	return some
}

// rowShape describes the values in a row. Apart from the first, the results are
// averages over the values that aren't blank.
func rowShape(row []string, width int) []float32 {
	var filled, runes, digits, letters, spaces, underscores, noLetters, long, lower, upper, caps float32
	distinct := map[string]bool{}
	for _, v := range row {
		if v == "" {
			continue
		}
		filled++
		distinct[v] = true
		n := utf8.RuneCountInString(v)
		runes += float32(min(n, 100))
		if n > 60 {
			long++
		}
		share := 1 / float32(n)
		var hasLetter, hasLower bool
		for _, r := range v {
			switch {
			case unicode.IsDigit(r):
				digits += share
			case unicode.IsLetter(r):
				letters += share
				hasLetter = true
				hasLower = hasLower || unicode.IsLower(r)
			case r == ' ':
				spaces += share
			case r == '_':
				underscores++
			}
		}
		if !hasLetter {
			noLetters++
		} else if !hasLower {
			caps++
		}
		if r, _ := utf8.DecodeRuneInString(v); unicode.IsLower(r) {
			lower++
		} else if unicode.IsUpper(r) {
			upper++
		}
	}
	n := max(filled, 1)
	return []float32{
		filled / float32(max(width, 1)),
		runes / n / 50,
		digits / n,
		letters / n,
		spaces / n,
		min(underscores/n, 2),
		noLetters / n,
		long / n,
		lower / n, // starts with a lowercase letter
		upper / n, // starts with a capital
		caps / n,  // has no lowercase letters
		float32(len(distinct)) / n,
	}
}

// columnFit describes how each value in the first row fits the values below it,
// averaged over the columns. For some, it also says how much better that is
// than how the second row fits those below that, since some columns have values
// that are all different.
func columnFit(rows [][]string) []float32 {
	var columns, pattern, nextPattern, length, nextLength, prefix, suffix, words, nextWords float32
	var repeated, maxRepeat float32
	var minPattern, minWords float32 = 1, 1
	for c, v := range rows[0] {
		var below []string
		for _, row := range rows[1:] {
			if c < len(row) && row[c] != "" {
				below = append(below, row[c])
			}
		}
		if v == "" || len(below) == 0 {
			continue
		}
		columns++

		p, nextP := patternShares(v, below)
		pattern += p
		nextPattern += nextP
		minPattern = min(minPattern, p)

		w, nextW := wordShares(v, below)
		words += w
		nextWords += nextW
		minWords = min(minWords, w)

		length += lengthDiff(v, below)
		if len(below) > 1 {
			nextLength += lengthDiff(below[0], below[1:])
		}

		start, end := sharedEnds(below)
		if !strings.HasPrefix(v, start) {
			prefix++
		}
		if !strings.HasSuffix(v, end) {
			suffix++
		}

		var same float32
		for _, b := range below {
			if b == v {
				same++
			}
		}
		if same > 0 {
			repeated++
			maxRepeat = max(maxRepeat, same/float32(len(below)))
		}
	}

	n := max(columns, 1)
	var oneRepeated float32
	if repeated == 1 {
		oneRepeated = 1
	}
	return []float32{
		pattern / n,
		(pattern - nextPattern) / n,
		minPattern,
		length / n,
		(length - nextLength) / n,
		prefix / n,
		suffix / n,
		words / n,
		(words - nextWords) / n,
		minWords,
		repeated / n,
		min(repeated, 5) / 5,
		oneRepeated,
		maxRepeat,
	}
}

// NameFeatures returns the last NumNameFeatures numbers of Features, which are
// the only ones that depend on names, for each of lists. Training uses it to try
// more than one list of names.
func NameFeatures(rows [][]string, lists []map[string]bool) []float32 {
	rows = trim(rows)
	some := someBelow(rows)
	x := make([]float32, 0, NumNameFeatures*len(lists))
	for _, names := range lists {
		x = append(x, nameFit(rows[0], some, names)...)
	}
	return x
}

// NameParts returns the words in s that names are compared with, in lowercase.
// Training builds the list of names from these.
func NameParts(s string) []string {
	var parts []string
	eachNamePart(s, func(word string) { parts = append(parts, word) })
	return parts
}

// nameFit returns the share of the values in the first row that are made only of
// words in names, and the share of its words that are in names. The last two
// results are how much more that is than in the average of the rows in below.
func nameFit(first []string, below [][]string, names map[string]bool) []float32 {
	values, words := nameShares(first, names)
	moreValues, moreWords := values, words
	for _, row := range below {
		v, w := nameShares(row, names)
		moreValues -= v / float32(len(below))
		moreWords -= w / float32(len(below))
	}
	return []float32{values, words, moreValues, moreWords}
}

// nameShares returns the first two results of nameFit, for any row.
func nameShares(row []string, names map[string]bool) (values, words float32) {
	var filled, allKnown, known, total float32
	for _, v := range row {
		if v == "" {
			continue
		}
		filled++
		var n, in float32
		eachNamePart(v, func(word string) {
			n++
			if names[word] {
				in++
			}
		})
		if n > 0 && in == n {
			allKnown++
		}
		known += in
		total += n
	}
	return allKnown / max(filled, 1), known / max(total, 1)
}

// eachNamePart calls f with every word in s, in lowercase. A word has only
// letters, and ends before a capital that follows a lowercase letter. So for
// "firstName2", the words are "first" and "name".
func eachNamePart(s string, f func(word string)) {
	start, wasLower := -1, false
	for i, r := range s {
		isLetter := unicode.IsLetter(r)
		if start >= 0 && (!isLetter || (wasLower && unicode.IsUpper(r))) {
			f(strings.ToLower(s[start:i]))
			start = -1
		}
		if isLetter && start < 0 {
			start = i
		}
		wasLower = unicode.IsLower(r)
	}
	if start >= 0 {
		f(strings.ToLower(s[start:]))
	}
}

// patternShares returns the share of the values below that have the same
// pattern as v; see appendPattern. The second result is the share of the values
// below the first of those that have the same pattern as that one.
func patternShares(v string, below []string) (share, next float32) {
	want := appendPattern(nil, v)
	wantNext := appendPattern(nil, below[0])
	var buf []byte
	for i, b := range below {
		buf = appendPattern(buf[:0], b)
		if bytes.Equal(buf, want) {
			share++
		}
		if i > 0 && bytes.Equal(buf, wantNext) {
			next++
		}
	}
	return share / float32(len(below)), next / float32(max(len(below)-1, 1))
}

// appendPattern appends the pattern of s to b. For "Main 42", that's "Aa 9".
func appendPattern(b []byte, s string) []byte {
	var last rune
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			r = '9'
		case unicode.IsUpper(r):
			r = 'A'
		case unicode.IsLetter(r):
			r = 'a'
		}
		if r != last {
			b = utf8.AppendRune(b, r)
			last = r
		}
	}
	return b
}

// wordShares returns the share of the words in v that any of the values below
// has too. The second result is the same for the first of the values below and
// those below that.
func wordShares(v string, below []string) (share, next float32) {
	// These count how often each word occurs, until it's found below.
	words, nextWords := map[string]int{}, map[string]int{}
	var total, nextTotal, found, nextFound int
	eachWord(nil, v, func(w []byte) { words[string(w)]++; total++ })
	eachWord(nil, below[0], func(w []byte) { nextWords[string(w)]++; nextTotal++ })

	find := func(m map[string]int, w []byte) int {
		n := m[string(w)]
		if n > 0 {
			delete(m, string(w))
		}
		return n
	}
	var buf []byte
	for i, b := range below {
		if len(words) == 0 && len(nextWords) == 0 {
			break
		}
		buf = eachWord(buf, b, func(w []byte) {
			found += find(words, w)
			if i > 0 {
				nextFound += find(nextWords, w)
			}
		})
	}
	return float32(found) / float32(max(total, 1)), float32(nextFound) / float32(max(nextTotal, 1))
}

// eachWord calls f with every run of letters and digits in s, in lowercase. The
// arg to f is only valid during the call. It returns buf, so that the caller can
// use it again.
func eachWord(buf []byte, s string, f func(word []byte)) []byte {
	buf = buf[:0]
	for _, r := range s {
		if r = unicode.ToLower(r); unicode.IsLetter(r) || unicode.IsDigit(r) {
			buf = utf8.AppendRune(buf, r)
		} else if len(buf) > 0 {
			f(buf)
			buf = buf[:0]
		}
	}
	if len(buf) > 0 {
		f(buf)
	}
	return buf[:0]
}

// lengthDiff returns how unusual the length of v is for its column, from 0 to 1.
func lengthDiff(v string, below []string) float32 {
	var sum, squares float64
	for _, b := range below {
		n := float64(utf8.RuneCountInString(b))
		sum += n
		squares += n * n
	}
	mean := sum / float64(len(below))
	deviation := math.Sqrt(max(squares/float64(len(below))-mean*mean, 0))
	diff := math.Abs(float64(utf8.RuneCountInString(v)) - mean)
	return float32(min(diff/(deviation+1), 5) / 5)
}

// sharedEnds returns the start and the end that all values have in common. Each
// is "" if it's a single byte, if there are fewer than three values, or if all
// values are the same.
func sharedEnds(values []string) (prefix, suffix string) {
	if len(values) < 3 {
		return "", ""
	}
	prefix, suffix = values[0], values[0]
	same := true
	for _, v := range values[1:] {
		same = same && v == values[0]
		for !strings.HasPrefix(v, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
		for !strings.HasSuffix(v, suffix) {
			suffix = suffix[1:]
		}
	}
	// Don't cut a character in half: two Chinese characters can share bytes.
	for !utf8.ValidString(prefix) {
		prefix = prefix[:len(prefix)-1]
	}
	for !utf8.ValidString(suffix) {
		suffix = suffix[1:]
	}
	if same || len(prefix) < 2 {
		prefix = ""
	}
	if same || len(suffix) < 2 {
		suffix = ""
	}
	return prefix, suffix
}
