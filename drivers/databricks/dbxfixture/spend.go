package dbxfixture

import (
	"context"
	"slices"
	"strconv"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// spendQuery returns one row: the account's usage so far this calendar month
// (UTC) in US dollars, at list price; the number of usage records that have no
// price; and the SKU, cloud and unit of each distinct kind of those. A record
// has no price if no row of list_prices matches it, or if that row's price is
// null.
//
// Free Genie usage doesn't count as having no price. Databricks doesn't bill
// it, and says that it isn't in list_prices. If it ever has a price, it counts.
// Paid Genie usage has another SKU.
// See https://docs.databricks.com/aws/en/genie/monitor-cost.
const spendQuery = `SELECT
  CAST(COALESCE(SUM(u.usage_quantity * p.pricing.effective_list.default), 0) AS DOUBLE),
  COUNT_IF(p.pricing.effective_list.default IS NULL),
  ARRAY_JOIN(ARRAY_SORT(COLLECT_SET(
    CASE WHEN p.pricing.effective_list.default IS NULL
      THEN CONCAT_WS(' ', u.sku_name, u.cloud, u.usage_unit) END
  )), ', ')
FROM system.billing.usage u
LEFT JOIN system.billing.list_prices p
  ON p.sku_name = u.sku_name
  AND p.cloud = u.cloud
  AND p.usage_unit = u.usage_unit
  AND p.currency_code = 'USD'
  AND u.usage_end_time >= p.price_start_time
  AND (p.price_end_time IS NULL OR u.usage_end_time < p.price_end_time)
WHERE u.usage_date >= DATE_TRUNC('MONTH', CURRENT_DATE())
  AND (p.pricing.effective_list.default IS NOT NULL OR u.sku_name IS DISTINCT FROM 'GENIE_FREE_USAGE')`

// Spend is an account's usage in a period, from [Fixture.MonthSpend].
type Spend struct {
	// UnpricedSKUs lists the kinds of usage that have no price, as SKU, cloud
	// and unit, separated by commas. It's empty if Unpriced is zero.
	UnpricedSKUs string

	// USD is the usage that has a price, in US dollars at list price.
	USD float64

	// Unpriced is the number of usage records that have no price, except for
	// usage that's known to be free. If it isn't zero, USD could be too low.
	Unpriced int64
}

// MonthSpend returns the Databricks account's usage so far this calendar
// month (UTC). It covers every workspace in the account, not only the
// fixture's. The amount is at list price, including any promotional price, but
// before credits and negotiated discounts, so it isn't what the account is
// billed. Databricks records usage with a lag of hours, so recent usage is
// missing.
func (f *Fixture) MonthSpend(ctx context.Context) (Spend, error) {
	rows, err := f.be.exec(ctx, "", "", spendQuery, nil)
	if err != nil {
		return Spend{}, errz.Wrap(err, "query month spend")
	}
	if len(rows) != 1 || len(rows[0]) != 3 || slices.Contains(rows[0], nil) {
		return Spend{}, errz.New("query month spend: unexpected result shape")
	}
	usd, err := strconv.ParseFloat(*rows[0][0], 64)
	if err != nil {
		return Spend{}, errz.Wrap(err, "query month spend: parse amount")
	}
	unpriced, err := strconv.ParseInt(*rows[0][1], 10, 64)
	if err != nil {
		return Spend{}, errz.Wrap(err, "query month spend: parse unpriced count")
	}
	return Spend{USD: usd, Unpriced: unpriced, UnpricedSKUs: *rows[0][2]}, nil
}
