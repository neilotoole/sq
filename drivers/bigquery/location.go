// Package bigquery implements the sq driver for Google BigQuery.
package bigquery

import (
	"net/url"
	"path/filepath"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/location"
)

// The query params of a location.
const (
	paramBillingProject  = "billing_project"
	paramCredentialsFile = "credentials_file"
)

// locInfo is the content of a location such as:
//
//	bigquery://project/dataset?billing_project=p2&credentials_file=/path/key.json
type locInfo struct {
	// Project holds the dataset.
	Project string

	// Dataset is the default dataset.
	Dataset string

	// BillingProject runs and pays for the jobs. It defaults to Project.
	BillingProject string

	// CredentialsFile is the path to a Google credentials file. If empty,
	// Google's application-default lookup applies.
	CredentialsFile string
}

// parseLocation parses loc, whose placeholders have been resolved. The
// returned error never includes any part of the location.
func parseLocation(loc string) (locInfo, error) {
	project, dataset, rawQuery, err := location.SplitBigQuery(loc)
	if err != nil {
		return locInfo{}, err
	}

	params, err := url.ParseQuery(rawQuery)
	if err != nil {
		// The error quotes a part of the query.
		return locInfo{}, errz.New("bigquery: invalid location: invalid query params")
	}

	info := locInfo{Project: project, Dataset: dataset, BillingProject: project}
	for name, vals := range params {
		var field *string
		switch name {
		case paramBillingProject:
			field = &info.BillingProject
		case paramCredentialsFile:
			field = &info.CredentialsFile
		default:
			// The name isn't shown, as it could be a mistyped secret.
			return locInfo{}, errz.New("bigquery: invalid location: unknown param")
		}

		switch {
		case len(vals) > 1:
			return locInfo{}, errz.Errorf("bigquery: invalid location: repeated param {%s}", name)
		case vals[0] == "":
			return locInfo{}, errz.Errorf("bigquery: invalid location: empty param {%s}", name)
		}
		*field = vals[0]
	}

	return info, nil
}

// validateLocation is like parseLocation, but loc can contain
// ${scheme:path} placeholders, whose values aren't known yet.
func validateLocation(loc string) error {
	masked, err := secret.ReplaceRefs(loc, func(int, secret.Ref) string { return "x" })
	if err != nil {
		return errz.New("bigquery: invalid location: invalid placeholder")
	}

	// A single placeholder can supply both the project and the dataset.
	before, _, _ := strings.Cut(masked, "?")
	if before == "bigquery://x" && strings.HasPrefix(loc, "bigquery://${") {
		masked = "bigquery://x/x" + strings.TrimPrefix(masked, before)
	}

	_, err = parseLocation(masked)
	return err
}

// canonicalLocation returns loc in the form that sq stores: a relative
// credentials_file path, or one starting with "~", is made absolute, using
// the cwd and home directories. Otherwise loc is returned unchanged, as it
// is if the path contains a placeholder.
func canonicalLocation(loc, home, cwd string) (string, error) {
	if err := validateLocation(loc); err != nil {
		return "", err
	}

	start, err := queryStart(loc)
	if err != nil || start < 0 {
		return loc, err
	}
	rawQuery := loc[start:]

	pairs := strings.Split(rawQuery, "&")
	for i, pair := range pairs {
		name, val, _ := strings.Cut(pair, "=")
		if decoded, err := url.QueryUnescape(name); err != nil || decoded != paramCredentialsFile {
			continue
		}
		refs, err := secret.ExtractRefs(val)
		if err != nil {
			return "", errz.New("bigquery: invalid location: invalid placeholder")
		}
		if len(refs) > 0 {
			return loc, nil
		}

		// The location is a template, in which "$$" is a literal "$".
		path, err := url.QueryUnescape(secret.Unescape(val))
		if err != nil {
			return "", errz.New("bigquery: invalid location: invalid query params")
		}

		abs := absPath(path, home, cwd)
		if abs == path {
			return loc, nil
		}
		pairs[i] = name + "=" + encodeParam(abs)
	}

	return loc[:start] + strings.Join(pairs, "&"), nil
}

// queryStart returns the offset of loc's query, after the first '?' that
// isn't in a placeholder, or -1 if loc has no query.
func queryStart(loc string) (int, error) {
	spans, err := secret.RefSpans(loc)
	if err != nil {
		return 0, errz.New("bigquery: invalid location: invalid placeholder")
	}

	from := 0
	for _, span := range spans {
		if i := strings.IndexByte(loc[from:span[0]], '?'); i >= 0 {
			return from + i + 1, nil
		}
		from = span[1]
	}
	if i := strings.IndexByte(loc[from:], '?'); i >= 0 {
		return from + i + 1, nil
	}
	return -1, nil
}

// absPath returns the absolute form of path, resolving a leading "~"
// against home, and a relative path against cwd.
func absPath(path, home, cwd string) string {
	switch {
	case path == "~":
		return home
	case strings.HasPrefix(path, "~/"), strings.HasPrefix(path, "~"+string(filepath.Separator)):
		return filepath.Join(home, path[2:])
	case filepath.IsAbs(path):
		return path
	case strings.HasPrefix(filepath.FromSlash(path), string(filepath.Separator)):
		// On Windows, a rooted path without a volume is on the cwd's volume.
		return filepath.Join(filepath.VolumeName(cwd)+string(filepath.Separator), path)
	default:
		return filepath.Join(cwd, path)
	}
}

// encodeParam encodes a query param value. It encodes "$", so that a value
// can't form a placeholder, and keeps "/" readable.
func encodeParam(val string) string {
	return strings.ReplaceAll(url.QueryEscape(val), "%2F", "/")
}
