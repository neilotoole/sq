package bigquery

import (
	"context"
	"fmt"

	"cloud.google.com/go/bigquery"

	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// Param returns v as a query parameter for a column of the GoogleSQL type typ,
// such as "NUMERIC", which has no type parameters. If v is nil, it's a NULL of
// that type. It panics if paramFor returns an error.
func Param(typ string, v any) *bigquery.QueryParameterValue {
	p, err := paramFor(&bigquery.FieldSchema{Name: "param", Type: bigquery.FieldType(typ)}, v)
	if err != nil {
		panic(fmt.Sprintf("%s parameter: %v", typ, err))
	}
	return p
}

// DryRun checks query, which can be a script, without running it. That's free. The
// source's dataset isn't the default one.
func DryRun(ctx context.Context, db sqlz.DB, query string) error {
	return withConnector(ctx, db, func(c *connector) error {
		q := c.client.Query(query)
		q.DryRun = true
		_, err := q.Run(ctx)
		return errw(err)
	})
}
