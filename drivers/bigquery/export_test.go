package bigquery

import (
	"fmt"

	"cloud.google.com/go/bigquery"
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
