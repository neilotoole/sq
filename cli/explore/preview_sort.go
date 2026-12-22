package explore

import (
	"cmp"
	"math"
	"slices"
	"strconv"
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
	p.find()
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
	number  decimal.Decimal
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
		return sortKey{rank: sortNumber, number: decimal.NewFromInt(v)}
	case decimal.Decimal:
		return sortKey{rank: sortNumber, number: v}
	case float64:
		switch {
		case math.IsNaN(v):
			return sortKey{rank: sortNaN}
		case math.IsInf(v, -1):
			return sortKey{rank: sortNegInf}
		case math.IsInf(v, 1):
			return sortKey{rank: sortPosInf}
		}
		return sortKey{rank: sortNumber, number: decimal.NewFromFloat(v)}
	case time.Time:
		return sortKey{rank: sortTime, instant: v}
	case string:
		if k == kind.Decimal {
			if d, err := decimal.NewFromString(v); err == nil {
				return sortKey{rank: sortNumber, number: d}
			}
		}
		if k == kind.Bytes {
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
