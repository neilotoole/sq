package location

import (
	"strings"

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
// split the location. There's no userinfo, so an '@' is permitted only in
// the query. The returned error never includes any part of loc.
func SplitBigQuery(loc string) (project, dataset, rawQuery string, err error) {
	rest, ok := strings.CutPrefix(loc, bigQueryPrefix)
	if !ok {
		return "", "", "", errz.Errorf("bigquery: location doesn't start with %q", bigQueryPrefix)
	}

	// masked has the same length as rest, so its offsets apply to rest.
	// A malformed placeholder is literal text.
	masked := rest
	if s, err := secret.ReplaceRefs(rest, func(_ int, ref secret.Ref) string {
		return strings.Repeat("x", len("${"+ref.Scheme+":"+ref.Path+"}"))
	}); err == nil {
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

	switch {
	case slash == 0:
		return "", "", "", errz.New("bigquery: invalid location: missing project")
	case strings.ContainsAny(masked[:slash], "@#"), !validBigQueryColon(project, masked[:slash]):
		return "", "", "", errz.New("bigquery: invalid location: invalid project")
	case strings.ContainsAny(masked[slash+1:end], "/@#"):
		return "", "", "", errz.New("bigquery: invalid location: invalid dataset")
	}

	return project, dataset, rawQuery, nil
}

// validBigQueryColon reports whether any colon in project is that of a
// domain-scoped project, "domain.tld:project". That excludes the likes of
// "user:password". A project that has a placeholder, and so differs from
// masked, can't be checked.
func validBigQueryColon(project, masked string) bool {
	domain, id, ok := strings.Cut(project, ":")
	if !ok || project != masked {
		return true
	}
	return strings.Contains(domain, ".") && id != "" && !strings.Contains(id, ":")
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
