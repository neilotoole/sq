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

	info := locInfo{Project: project, Dataset: dataset, BillingProject: project}
	if err = info.applyParams(rawQuery); err != nil {
		return locInfo{}, err
	}
	return info, nil
}

// applyParams sets the fields of info from the location's query.
func (info *locInfo) applyParams(rawQuery string) error {
	params, err := url.ParseQuery(rawQuery)
	if err != nil {
		// The error quotes a part of the query.
		return errz.New("bigquery: invalid location: invalid query params")
	}

	for name, vals := range params {
		var field *string
		switch name {
		case paramBillingProject:
			field = &info.BillingProject
		case paramCredentialsFile:
			field = &info.CredentialsFile
		default:
			// The name isn't shown, as it could be a mistyped secret.
			return errz.New("bigquery: invalid location: unknown param")
		}

		switch {
		case len(vals) > 1:
			return errz.Errorf("bigquery: invalid location: repeated param {%s}", name)
		case vals[0] == "":
			return errz.Errorf("bigquery: invalid location: empty param {%s}", name)
		}
		*field = vals[0]
	}

	return nil
}

// validateLocation is like parseLocation, but loc can contain
// ${scheme:path} placeholders, whose values aren't known yet.
func validateLocation(loc string) error {
	errPlaceholder := errz.New("bigquery: invalid location: invalid placeholder")
	if _, err := secret.ExtractRefs(loc); err != nil {
		return errPlaceholder
	}

	_, _, rawQuery, err := location.SplitBigQuery(loc)
	if err != nil {
		return err
	}

	// A placeholder's text could contain '&' or '%'.
	masked, err := location.MaskRefs(rawQuery)
	if err != nil {
		return errPlaceholder
	}
	return (&locInfo{}).applyParams(masked)
}

// canonicalLocation returns loc in the form that sq stores: a relative
// credentials_file path, or one starting with "~", is made absolute, using
// the directory that cwd or home returns. Otherwise loc is returned unchanged,
// as it is if the path contains a placeholder.
func canonicalLocation(loc string, home, cwd func() (string, error)) (string, error) {
	if err := validateLocation(loc); err != nil {
		return "", err
	}

	_, _, rawQuery, err := location.SplitBigQuery(loc)
	if err != nil {
		return "", err
	}
	if rawQuery == "" {
		return loc, nil
	}
	// An '&' inside a placeholder doesn't separate params.
	masked, err := location.MaskRefs(rawQuery)
	if err != nil {
		return "", errz.New("bigquery: invalid location: invalid placeholder")
	}

	var pairs []string
	offset := 0
	for maskedPair := range strings.SplitSeq(masked, "&") {
		pairs = append(pairs, rawQuery[offset:offset+len(maskedPair)])
		offset += len(maskedPair) + 1
	}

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

		abs, err := absPath(path, home, cwd)
		if err != nil {
			return "", err
		}
		if abs == path {
			return loc, nil
		}
		pairs[i] = name + "=" + encodeParam(abs)
	}

	return loc[:len(loc)-len(rawQuery)] + strings.Join(pairs, "&"), nil
}

// absPath returns the absolute form of path, resolving a leading "~"
// against the directory that home returns, and a relative path against that of
// cwd. It calls home or cwd only if it needs the directory.
func absPath(path string, home, cwd func() (string, error)) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}

	sep := string(filepath.Separator)
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~"+sep) {
		dir, err := home()
		if err != nil {
			return "", errz.Err(err)
		}
		return filepath.Join(dir, path[1:]), nil
	}

	dir, err := cwd()
	if err != nil {
		return "", errz.Err(err)
	}
	if strings.HasPrefix(filepath.FromSlash(path), sep) {
		// On Windows, a rooted path without a volume is on the cwd's volume.
		dir = filepath.VolumeName(dir) + sep
	}
	return filepath.Join(dir, path), nil
}

// encodeParam encodes a query param value. It encodes "$", so that a value
// can't form a placeholder, and keeps "/" readable.
func encodeParam(val string) string {
	return strings.ReplaceAll(url.QueryEscape(val), "%2F", "/")
}
