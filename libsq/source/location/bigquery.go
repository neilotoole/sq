package location

import (
	"slices"
	"strings"
	"unicode"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

const bigQueryPrefix = "bigquery://"

// SplitBigQuery splits a BigQuery location of the form
// "bigquery://project/dataset[?query]". A domain-scoped project such as
// "example.com:my-project" contains a colon that isn't a port, so the
// location can't be parsed with net/url.
//
// Each part is returned as it appears in loc, without URL decoding. loc can
// contain ${scheme:path} placeholders: a '/' or '?' inside one doesn't
// split the location. Outside placeholders, the project and dataset have no
// '%' or whitespace, and, as there's no userinfo, an '@' is permitted only
// in the query. The returned error never includes any part of loc.
func SplitBigQuery(loc string) (project, dataset, rawQuery string, err error) {
	return splitBigQuery(loc, nil)
}

// splitBigQuery implements SplitBigQuery for a location whose placeholders
// may have been swapped for sentinels (see withPlaceholdersPreserved).
func splitBigQuery(loc string, sentinels []string) (project, dataset, rawQuery string, err error) {
	rest, ok := strings.CutPrefix(loc, bigQueryPrefix)
	if !ok {
		return "", "", "", errz.Errorf("bigquery: location doesn't start with %q", bigQueryPrefix)
	}

	// The offsets in masked apply to rest. A malformed placeholder is
	// literal text.
	masked := rest
	if s, err := MaskRefs(rest); err == nil {
		masked = s
	}

	end := strings.IndexByte(masked, '?')
	if end < 0 {
		end = len(masked)
	} else {
		rawQuery = rest[end+1:]
	}

	slash := strings.IndexByte(masked[:end], '/')
	if slash < 0 || slash == end-1 {
		return "", "", "", errz.New("bigquery: invalid location: missing dataset")
	}
	project, dataset = rest[:slash], rest[slash+1:end]

	// The colon of a project that has a placeholder can't be checked.
	templated := project != masked[:slash] ||
		slices.ContainsFunc(sentinels, func(s string) bool { return strings.Contains(project, s) })

	switch {
	case slash == 0:
		return "", "", "", errz.New("bigquery: invalid location: missing project")
	case hasInvalidBigQueryChar(masked[:slash], "@#%"), !templated && !validBigQueryColon(project):
		return "", "", "", errz.New("bigquery: invalid location: invalid project")
	case hasInvalidBigQueryChar(masked[slash+1:end], "/@#%"):
		return "", "", "", errz.New("bigquery: invalid location: invalid dataset")
	}

	return project, dataset, rawQuery, nil
}

// MaskRefs returns s with each byte of each ${scheme:path} placeholder
// replaced with 'x', so that offsets into the result apply to s. An error
// is returned if a placeholder is malformed.
func MaskRefs(s string) (string, error) {
	spans, err := secret.RefSpans(s)
	if err != nil {
		return "", err
	}

	b := []byte(s)
	for _, span := range spans {
		for i := span[0]; i < span[1]; i++ {
			b[i] = 'x'
		}
	}
	return string(b), nil
}

// hasInvalidBigQueryChar reports whether s, a project or dataset, has
// whitespace or any of chars.
func hasInvalidBigQueryChar(s, chars string) bool {
	return strings.ContainsAny(s, chars) || strings.ContainsFunc(s, unicode.IsSpace)
}

// validBigQueryColon reports whether any colon in project is that of a
// domain-scoped project, "domain.tld:project". That excludes the likes of
// "user:password".
func validBigQueryColon(project string) bool {
	domain, id, ok := strings.Cut(project, ":")
	return !ok || (strings.Contains(domain, ".") && id != "" && !strings.Contains(id, ":"))
}

// isUnambiguousBigQuery reports whether loc is a BigQuery location that
// can't be a mistyped "user:password@host". A "user.name:password" passes
// for a domain-scoped project, so each '@', or "%40", in the query must be
// in the value of credentials_file, the only param that can hold one.
func isUnambiguousBigQuery(loc string, sentinels []string) bool {
	_, _, rawQuery, err := splitBigQuery(loc, sentinels)
	if err != nil {
		return false
	}
	// A placeholder's text isn't a part of the query.
	if masked, err := MaskRefs(rawQuery); err == nil {
		rawQuery = masked
	}
	for pair := range strings.SplitSeq(rawQuery, "&") {
		name, _, hasValue := strings.Cut(pair, "=")
		if containsAtSign(pair) && (name != "credentials_file" || !hasValue) {
			return false
		}
	}
	return true
}

// parseBigQuery parses a bigquery:// location into fields. The project is
// the Hostname, and the dataset is the source's Name.
func parseBigQuery(loc string, fields *Fields) (*Fields, error) {
	project, dataset, _, err := SplitBigQuery(loc)
	if err != nil {
		return nil, errz.Wrap(err, "parse location")
	}

	fields.Scheme = string(drivertype.BigQuery)
	fields.DriverType = drivertype.BigQuery
	fields.DSN = loc
	fields.Hostname = project
	fields.Name = dataset
	return fields, nil
}
