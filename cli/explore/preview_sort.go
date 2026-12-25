package explore

import (
	"cmp"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/kind"
)

// Always start from fetch order so equal values stay in that order,
// including when the user changes the sort column or direction.
func (p *previewBuffer) sort(descending bool) {
	p.sortCol, p.descending = p.col, descending
	p.order = make([]int, len(p.rows))
	keys := make([]sortKey, len(p.rows))
	for i, rec := range p.rows {
		p.order[i] = i
		keys[i] = previewKey(p.meta[p.col].Kind(), rec[p.col])
	}
	slices.SortStableFunc(p.order, func(i, j int) int {
		if descending {
			return keys[j].compare(keys[i])
		}
		return keys[i].compare(keys[j])
	})
	p.row, p.top = 0, 0
}

// SQLite can return several types in the same column. Give each group a
// consistent rank and compare integers, floats and decimals numerically.
const (
	sortNull = iota
	sortBool
	sortNaN
	sortNegInf
	sortNumber
	sortPosInf
	sortTime
	sortText
	sortBytes
)

type sortKey struct {
	instant time.Time
	number  *big.Rat
	text    string
	rank    int
}

func (k sortKey) compare(other sortKey) int {
	switch {
	case k.rank != other.rank:
		return cmp.Compare(k.rank, other.rank)
	case k.rank == sortNumber:
		return k.number.Cmp(other.number)
	case k.rank == sortTime:
		return k.instant.Compare(other.instant)
	default:
		return cmp.Compare(k.text, other.text)
	}
}

func previewKey(k kind.Kind, v any) sortKey {
	switch v := v.(type) {
	case bool:
		return sortKey{rank: sortBool, text: strconv.FormatBool(v)}
	case int64:
		return sortKey{rank: sortNumber, number: new(big.Rat).SetInt64(v)}
	case decimal.Decimal:
		return sortKey{rank: sortNumber, number: v.Rat()}
	case float64:
		switch {
		case math.IsNaN(v):
			return sortKey{rank: sortNaN}
		case math.IsInf(v, -1):
			return sortKey{rank: sortNegInf}
		case math.IsInf(v, 1):
			return sortKey{rank: sortPosInf}
		}
		// The shortest decimal spelling may round past an adjacent integer.
		return sortKey{rank: sortNumber, number: new(big.Rat).SetFloat64(v)}
	case time.Time:
		return sortKey{rank: sortTime, instant: v}
	case string:
		switch k { //nolint:exhaustive
		case kind.Decimal:
			if d, err := decimal.NewFromString(v); err == nil {
				return sortKey{rank: sortNumber, number: d.Rat()}
			}
		case kind.Time:
			if d, ok := parseSQLTime(v); ok {
				return sortKey{rank: sortTime, instant: (time.Time{}).Add(d)}
			}
		case kind.Bytes:
			return sortKey{rank: sortBytes, text: v}
		}
		return sortKey{rank: sortText, text: v}
	case []byte:
		if v != nil {
			return sortKey{rank: sortBytes, text: string(v)}
		}
	}
	return sortKey{rank: sortNull}
}

// MySQL TIME is a signed duration with up to three hour digits.
// SQLite also allows times without seconds.
// Keep the sign separate so it applies to the fractional part too.
func parseSQLTime(s string) (time.Duration, bool) {
	s, negative := strings.CutPrefix(s, "-")
	hours, rest, ok := strings.Cut(s, ":")
	if !ok || len(hours) < 2 || len(hours) > 3 {
		return 0, false
	}
	h, err := strconv.Atoi(hours)
	if err != nil || h < 0 {
		return 0, false
	}
	layout := "04:05"
	if len(rest) == 2 {
		layout = "04"
	}
	t, err := time.Parse(layout, rest)
	if err != nil {
		return 0, false
	}
	d := time.Duration(h)*time.Hour + time.Duration(t.Minute())*time.Minute +
		time.Duration(t.Second())*time.Second + time.Duration(t.Nanosecond())
	if negative {
		d = -d
	}
	return d, true
}
