package location

import (
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

const bigQueryPrefix = "bigquery://"

// The problems that splitBigQuery words differently.
const (
	problemBigQueryScheme = "doesn't start with '" + bigQueryPrefix + "'"
	problemNoProject      = "no project"
	problemNoDataset      = "no dataset"
)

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
	p, serr := readBigQuery(loc, sentinels)
	if serr != nil {
		switch serr.problem {
		case problemBigQueryScheme:
			err = errz.Errorf("bigquery: location doesn't start with %q", bigQueryPrefix)
		case problemNoProject:
			err = errz.New("bigquery: invalid location: missing project")
		case problemNoDataset:
			err = errz.New("bigquery: invalid location: missing dataset")
		default:
			err = errz.New("bigquery: invalid location: " + serr.problem)
		}
		return "", "", "", err
	}

	for _, pt := range p.parts {
		switch pt.kind { //nolint:exhaustive
		case partHost:
			project = loc[pt.start:pt.end]
		case partDatabase:
			dataset = loc[pt.start:pt.end]
			rawQuery = loc[min(pt.end+1, len(loc)):]
		}
	}
	return project, dataset, rawQuery, nil
}

// readBigQuery parses loc, whose placeholders may have been swapped for sentinels. Unlike
// locData.parse, it takes a malformed placeholder for literal text. A NUL is an error,
// unless it's the sentinel.
func readBigQuery(loc string, sentinels []string) (parsed, *syntaxError) {
	p := parsed{typ: drivertype.BigQuery, syntax: syntaxBigQuery, shape: loc}
	if i := strings.IndexByte(loc, 0); i >= 0 && !slices.Contains(sentinels, "\x00") {
		return p, &syntaxError{"NUL isn't allowed", i}
	}
	for _, sentinel := range sentinels {
		// The parser takes a NUL for part of a placeholder.
		p.shape = strings.ReplaceAll(p.shape, sentinel, strings.Repeat("\x00", len(sentinel)))
	}
	err := p.parseBigQuery()
	return p, err
}

// parseBigQuery sets the parts of p, whose shape is a BigQuery location. The project is
// the host, and the dataset is the database. It isn't read with net/url, because the colon
// of a domain-scoped project isn't before a port.
//
// An "@" in the query, other than in the value of credentials_file, sets hide. A
// "user.name:password" passes for a domain-scoped project, so the "@" can be the one
// before a host. A ":" in the dataset sets it too, because a dataset can't have one.
func (p *parsed) parseBigQuery() *syntaxError {
	if !strings.HasPrefix(p.shape, bigQueryPrefix) {
		return &syntaxError{problemBigQueryScheme, -1}
	}

	// A '/' or '?' in a placeholder doesn't split the location, even if it's resolved.
	masked := p.shape
	if s, err := MaskRefs(masked); err == nil {
		masked = s
	}

	start := len(bigQueryPrefix)
	end := indexFrom(masked, start, "?")
	slash := indexFrom(masked[:end], start, "/")
	p.authority = span{start, slash}
	project, maskedProject := p.shape[start:slash], masked[start:slash]
	switch {
	case slash >= end-1:
		return &syntaxError{problemNoDataset, min(slash+1, end)}
	case slash == start:
		return &syntaxError{problemNoProject, start}
	case hasInvalidBigQueryChar(maskedProject, "@#%"), !validBigQueryProject(project, maskedProject):
		return &syntaxError{"invalid project", start}
	case hasInvalidBigQueryChar(masked[slash+1:end], "/@#%"):
		return &syntaxError{"invalid dataset", slash + 1}
	}

	p.hide = strings.Contains(masked[slash+1:end], ":")
	p.parts = append(p.parts,
		part{kind: partHost, span: p.authority},
		part{kind: partDatabase, span: span{slash + 1, end}},
	)
	// The driver reads the query with url.ParseQuery, which splits it as addURLParam does.
	for i := end + 1; i < len(p.shape); {
		param := span{i, indexFrom(p.shape, i, "&")}
		p.addURLParam(param, urlRules{})
		i = param.end + 1
	}
	for pair := range strings.SplitSeq(masked[min(end+1, len(masked)):], "&") {
		name, _, hasValue := strings.Cut(pair, "=")
		if decoded, err := url.QueryUnescape(name); err == nil {
			name = decoded // As the driver reads it.
		}
		if containsAtSign(pair) && (name != "credentials_file" || !hasValue) {
			p.hide = true
		}
	}
	return nil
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

// validBigQueryProject is validBigQueryColon for text that can have a placeholder, whose
// colon can't be checked. Arg masked is text with its placeholders masked.
func validBigQueryProject(text, masked string) bool {
	return text != masked || strings.ContainsRune(text, 0) || validBigQueryColon(text)
}

// isBadBillingProject returns true if the value of pt is BigQuery's billing_project, and
// has a colon that no project can have, as in "alice:hunter2".
func (p parsed) isBadBillingProject(pt part) bool {
	if p.typ != drivertype.BigQuery || !strings.EqualFold(pt.key, "billing_project") {
		return false
	}
	value := p.value(pt)
	return !validBigQueryProject(value, p.valueOutsideRefs(pt))
}

// isPastedCredentials returns true if the value of pt is BigQuery's credentials_file, and
// has a "{" or a quote outside a placeholder. It's then probably the JSON of the
// credentials, not the path of their file.
func (p parsed) isPastedCredentials(pt part) bool {
	return p.typ == drivertype.BigQuery && strings.EqualFold(pt.key, "credentials_file") &&
		strings.ContainsAny(p.valueOutsideRefs(pt), `{"`)
}

// valueOutsideRefs is value with each placeholder masked, even in a resolved location.
func (p parsed) valueOutsideRefs(pt part) string {
	masked := p // A copy.
	if s, err := MaskRefs(p.shape); err == nil {
		masked.shape = s
	}
	return masked.value(pt)
}

// isUnambiguousBigQuery reports whether loc is a BigQuery location that
// can't be a mistyped "user:password@host".
func isUnambiguousBigQuery(loc string, sentinels []string) bool {
	p, err := readBigQuery(loc, sentinels)
	return err == nil && !p.hide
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
