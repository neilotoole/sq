package dbxfixture

import (
	"context"
	"strconv"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// spendQuery returns one row: the account's usage so far this calendar month
// (UTC) in US dollars, at list price, and the number of usage records that
// have no matching price.
const spendQuery = `SELECT
  CAST(COALESCE(SUM(u.usage_quantity * p.pricing.effective_list.default), 0) AS DOUBLE),
  COUNT_IF(p.sku_name IS NULL)
FROM system.billing.usage u
LEFT JOIN system.billing.list_prices p
  ON p.sku_name = u.sku_name
  AND p.cloud = u.cloud
  AND p.usage_unit = u.usage_unit
  AND p.currency_code = 'USD'
  AND u.usage_end_time >= p.price_start_time
  AND (p.price_end_time IS NULL OR u.usage_end_time < p.price_end_time)
WHERE u.usage_date >= DATE_TRUNC('MONTH', CURRENT_DATE())`

// MonthSpend returns the Databricks account's usage so far this calendar
// month (UTC), in US dollars. It covers every workspace in the account, not
// only the fixture's. The amount is at list price, before any credits or
// discounts, so it isn't what the account is billed. Databricks records usage
// with a lag of hours, so recent usage is missing.
//
// It returns an error if any usage has no price, because the total would be
// too low.
func (f *Fixture) MonthSpend(ctx context.Context) (float64, error) {
	rows, err := f.be.exec(ctx, "", "", spendQuery, nil)
	if err != nil {
		return 0, errz.Wrap(err, "query month spend")
	}
	if len(rows) != 1 || len(rows[0]) != 2 || rows[0][0] == nil || rows[0][1] == nil {
		return 0, errz.New("query month spend: unexpected result shape")
	}
	usd, err := strconv.ParseFloat(*rows[0][0], 64)
	if err != nil {
		return 0, errz.Wrap(err, "query month spend: parse amount")
	}
	unpriced, err := strconv.ParseInt(*rows[0][1], 10, 64)
	if err != nil {
		return 0, errz.Wrap(err, "query month spend: parse unpriced count")
	}
	if unpriced != 0 {
		return 0, errz.Errorf("query month spend: %d usage records have no price", unpriced)
	}
	return usd, nil
}
