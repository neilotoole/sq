package main

import (
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// decimalRe matches a plain decimal number, as MySQL returns DECIMAL values.
var decimalRe = regexp.MustCompile(`^-?\d+(\.\d+)?$`)

// literal returns v as a SQL literal in the Databricks dialect for a column of type
// dbxType, as written in the Databricks Sakila tables file. A nil v is NULL.
//
// Strings are single-quoted with backslash escapes. Databricks reads two
// adjacent literals as one string, so the SQL-standard doubled quote
// ('O”Brien') silently drops the quote (it reads as "OBrien"); a backslash
// escape ('O\'Brien') round-trips exactly. Verified 2026-12-09.
func literal(dbxType string, v any) (string, error) {
	if v == nil {
		return "NULL", nil
	}

	typ := strings.ToUpper(dbxType)
	switch {
	case typ == "BOOLEAN":
		b, ok := v.(bool)
		if !ok {
			return "", typeErr(dbxType, v)
		}
		return strconv.FormatBool(b), nil

	case typ == "INT" || typ == "SMALLINT" || typ == "BIGINT":
		n, ok := v.(int64)
		if !ok {
			return "", typeErr(dbxType, v)
		}
		return strconv.FormatInt(n, 10), nil

	case strings.HasPrefix(typ, "DECIMAL"):
		s, ok := v.(string)
		if !ok || !decimalRe.MatchString(s) {
			return "", typeErr(dbxType, v)
		}
		return s, nil

	case typ == "STRING" || strings.HasPrefix(typ, "VARCHAR") || strings.HasPrefix(typ, "CHAR"):
		s, ok := v.(string)
		if !ok {
			return "", typeErr(dbxType, v)
		}
		return quote(s), nil

	case typ == "BINARY":
		b, ok := v.([]byte)
		if !ok {
			return "", typeErr(dbxType, v)
		}
		return "X'" + strings.ToUpper(hex.EncodeToString(b)) + "'", nil

	case typ == "ARRAY<STRING>":
		// A MySQL SET value, such as "Trailers,Deleted Scenes".
		s, ok := v.(string)
		if !ok {
			return "", typeErr(dbxType, v)
		}
		if s == "" {
			return "CAST(array() AS ARRAY<STRING>)", nil
		}
		return "split(" + quote(s) + ", ',')", nil

	case typ == "TIMESTAMP_NTZ":
		t, ok := v.(time.Time)
		if !ok {
			return "", typeErr(dbxType, v)
		}
		if t.Nanosecond() != 0 {
			return "TIMESTAMP_NTZ'" + t.Format("2006-01-02 15:04:05.999999") + "'", nil
		}
		return "TIMESTAMP_NTZ'" + t.Format("2006-01-02 15:04:05") + "'", nil
	}

	return "", errz.Errorf("unsupported Databricks type {%s}", dbxType)
}

// quote returns s as a single-quoted Databricks string literal.
func quote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return "'" + s + "'"
}

func typeErr(dbxType string, v any) error {
	return errz.Errorf("value %v (%T) does not fit Databricks type {%s}", v, v, dbxType)
}
