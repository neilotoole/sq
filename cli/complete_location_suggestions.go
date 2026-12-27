package cli

import (
	"log/slog"
	"net/url"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/xo/dburl"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// parseSourceLoc parses a source location string. dburl.Parse is used
// for schemes dburl knows; rqlite and databricks fall back to net/url
// since dburl does not recognize them. BigQuery uses
// location.SplitBigQuery, because net/url rejects a domain-scoped project
// such as "example.com:my-proj": the project is the Host, and the dataset
// is the Path. The returned *dburl.URL wraps the parsed URL so callers can
// read User/Host/Path/RawQuery uniformly.
//
// The location is first passed through location.StripSecrets: every
// field parsed here can end up in shell-completion candidates echoed
// to the terminal, which must never carry inline passwords or secret
// query parameter values.
//
// A userinfo password surviving StripSecrets is a pure ${scheme:path}
// placeholder, whose characters net/url rejects in userinfo. The
// password is therefore replaced with a benign digit sentinel before
// parsing so placeholder-password sources still contribute completion
// suggestions (see sentinelizePlaceholderPassword). Callers must not
// read the password from the returned URL; no completion candidate
// carries a password, so none does.
//
// On parse failure the underlying url.Parse / dburl.Parse error is
// intentionally NOT wrapped: those errors embed the raw input
// verbatim (e.g. `parse "postgres://alice:hunter2@host": ...`), and
// the result is fed into callers' Warn logs. The returned error is
// a stack-traced sentinel describing the failure category; callers
// should log the redacted location separately.
func parseSourceLoc(loc string, typ drivertype.Type) (*dburl.URL, error) {
	if loc = location.StripSecrets(loc); loc == "" {
		return nil, errz.New("parse location: can't tell which part is the password")
	}
	loc = sentinelizePlaceholderPassword(loc)
	if typ == drivertype.BigQuery {
		project, dataset, rawQuery, err := location.SplitBigQuery(loc)
		if err != nil {
			return nil, errz.Errorf("parse %s location", typ)
		}
		scheme := string(typ)
		u := url.URL{Scheme: scheme, Host: project, Path: "/" + dataset, RawQuery: rawQuery}
		return &dburl.URL{URL: u, OriginalScheme: scheme}, nil
	}
	if typ == drivertype.Rqlite || typ == drivertype.Databricks {
		u, err := url.Parse(loc)
		if err != nil {
			return nil, errz.Errorf("parse %s location", typ)
		}
		return &dburl.URL{URL: *u, OriginalScheme: u.Scheme}, nil
	}
	du, err := dburl.Parse(loc)
	if err != nil {
		return nil, errz.New("parse location")
	}
	return du, nil
}

// sentinelizePlaceholderPassword replaces each ${scheme:path}
// placeholder ref in loc's userinfo password with the digit "0".
// net/url rejects '$', '{', and '}' in userinfo, so a placeholder
// password such as "postgres://alice:${keyring:pg}@host/db" (which
// location.StripSecrets keeps verbatim: placeholders are config-
// visible text, not secrets) would otherwise fail the parse gate and
// the source would contribute nothing to completion. The returned
// value is parse fodder only; callers offer the original text to the
// user. Refs outside the userinfo password (e.g. query values, which
// parse fine; or usernames, which must keep failing the gate lest the
// sentinel be offered as a username suggestion) are left verbatim.
func sentinelizePlaceholderPassword(loc string) string {
	schemeIdx := strings.Index(loc, "://")
	if schemeIdx < 0 {
		return loc
	}
	authority := loc[schemeIdx+3:]
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		return loc
	}
	userinfo := authority[:at]
	colon := strings.IndexByte(userinfo, ':')
	if colon < 0 {
		return loc
	}
	passwd := userinfo[colon+1:]
	if !strings.Contains(passwd, "${") {
		return loc
	}
	refs, err := secret.ExtractRefs(passwd)
	if err != nil || len(refs) == 0 {
		return loc
	}
	for _, ref := range refs {
		passwd = strings.Replace(passwd, "${"+ref.Scheme+":"+ref.Path+"}", "0", 1)
	}
	i := schemeIdx + 3
	return loc[:i+colon+1] + passwd + loc[i+at:]
}

// locSuggestions provides historical and contextual values that the
// completer offers to the user. It implements driver.Suggestions.
// Backed by source.Collection.
type locSuggestions struct {
	coll *source.Collection
	log  *slog.Logger
	typ  drivertype.Type
}

// newLocSuggestions constructs a locSuggestions for the given driver
// type.
func newLocSuggestions(coll *source.Collection, typ drivertype.Type,
	log *slog.Logger,
) *locSuggestions {
	return &locSuggestions{coll: coll, typ: typ, log: log}
}

// Values implements driver.Suggestions.
func (s *locSuggestions) Values(kind driver.SegmentKind) []string {
	switch kind {
	case driver.SegCredentials:
		return s.usernames()
	case driver.SegAuthority:
		return s.hosts()
	case driver.SegPathName:
		return s.pathNames()
	case driver.SegPathFile:
		return s.pathFiles()
	case driver.SegConnParams:
		return nil
	default:
		return nil
	}
}

// Tails implements driver.Suggestions.
func (s *locSuggestions) Tails(kind driver.SegmentKind) []string {
	switch kind {
	case driver.SegAuthority:
		return s.hostsWithPathAndQuery()
	case driver.SegConnParams:
		return s.pathsWithQueries()
	case driver.SegCredentials, driver.SegPathName, driver.SegPathFile:
		return nil
	default:
		return nil
	}
}

// Locations implements driver.Suggestions. Each location is stripped
// of inline secrets (see location.StripSecrets) before joining the
// candidate pool; locations that don't parse even after stripping are
// skipped, because stripping can't be verified on a malformed input.
// The parse gate tolerates a ${scheme:path} placeholder password (see
// parseSourceLoc), so such locations join the pool with the
// placeholder text intact: placeholders are config-visible text, not
// secrets.
func (s *locSuggestions) Locations() []string {
	var locs []string
	_ = s.coll.Visit(func(src *source.Source) error {
		if src.Type() != s.typ {
			return nil
		}
		loc := location.StripSecrets(src.Location.Reveal())
		if _, err := parseSourceLoc(loc, s.typ); err != nil {
			// Log the handle, not the location: the location failed to
			// parse, and both Redact and StripSecrets keep a secret under
			// a query key they don't recognize (gh1561).
			s.log.Warn("Parse source location",
				lga.Handle, src.Handle, lga.Scheme, location.Scheme(loc), lga.Err, err)
			return nil
		}
		locs = append(locs, loc)
		return nil
	})
	locs = lo.Uniq(locs)
	slices.Sort(locs)
	return locs
}

func (s *locSuggestions) usernames() []string {
	var unames []string
	_ = s.coll.Visit(func(src *source.Source) error {
		if src.Type() != s.typ {
			return nil
		}
		du, err := parseSourceLoc(src.Location.Reveal(), s.typ)
		if err != nil {
			s.log.Warn("Parse source location",
				lga.Handle, src.Handle, lga.Scheme, location.Scheme(src.Location.Reveal()), lga.Err, err)
			return nil
		}
		if du.User != nil {
			if uname := du.User.Username(); uname != "" {
				unames = append(unames, uname)
			}
		}
		return nil
	})
	unames = lo.Uniq(unames)
	slices.Sort(unames)
	return unames
}

func (s *locSuggestions) hosts() []string {
	var hosts []string
	_ = s.coll.Visit(func(src *source.Source) error {
		if src.Type() != s.typ {
			return nil
		}
		du, err := parseSourceLoc(src.Location.Reveal(), s.typ)
		if err != nil {
			s.log.Warn("Parse source location",
				lga.Handle, src.Handle, lga.Scheme, location.Scheme(src.Location.Reveal()), lga.Err, err)
			return nil
		}
		hosts = append(hosts, du.Host)
		return nil
	})
	hosts = lo.Uniq(hosts)
	slices.Sort(hosts)
	return hosts
}

func (s *locSuggestions) pathNames() []string {
	var names []string
	_ = s.coll.Visit(func(src *source.Source) error {
		if src.Type() != s.typ {
			return nil
		}
		du, err := parseSourceLoc(src.Location.Reveal(), s.typ)
		if err != nil {
			s.log.Warn("Parse source location",
				lga.Handle, src.Handle, lga.Scheme, location.Scheme(src.Location.Reveal()), lga.Err, err)
			return nil
		}
		if s.typ == drivertype.MSSQL && du.RawQuery != "" {
			vals, err := url.ParseQuery(du.RawQuery)
			if err == nil {
				if db := vals.Get("database"); db != "" {
					names = append(names, db)
				}
			}
			return nil
		}
		if du.Path != "" {
			names = append(names, strings.TrimPrefix(du.Path, "/"))
		}
		return nil
	})
	names = lo.Uniq(names)
	slices.Sort(names)
	return names
}

func (s *locSuggestions) pathFiles() []string {
	// For file-based drivers (sqlite, duckdb), the "path file"
	// portion of the location is the file path.
	var paths []string
	_ = s.coll.Visit(func(src *source.Source) error {
		if src.Type() != s.typ {
			return nil
		}
		du, err := parseSourceLoc(src.Location.Reveal(), s.typ)
		if err != nil {
			s.log.Warn("Parse source location",
				lga.Handle, src.Handle, lga.Scheme, location.Scheme(src.Location.Reveal()), lga.Err, err)
			return nil
		}
		if du.Path != "" {
			paths = append(paths, du.Path)
		}
		return nil
	})
	paths = lo.Uniq(paths)
	slices.Sort(paths)
	return paths
}

func (s *locSuggestions) hostsWithPathAndQuery() []string {
	var values []string
	_ = s.coll.Visit(func(src *source.Source) error {
		if src.Type() != s.typ {
			return nil
		}
		du, err := parseSourceLoc(src.Location.Reveal(), s.typ)
		if err != nil {
			s.log.Warn("Parse source location",
				lga.Handle, src.Handle, lga.Scheme, location.Scheme(src.Location.Reveal()), lga.Err, err)
			return nil
		}
		v := stripSchemeAndUser(du.URL)
		if v != "" {
			values = append(values, v)
		}
		return nil
	})
	values = lo.Uniq(values)
	slices.Sort(values)
	return values
}

func (s *locSuggestions) pathsWithQueries() []string {
	var values []string
	_ = s.coll.Visit(func(src *source.Source) error {
		if src.Type() != s.typ {
			return nil
		}
		du, err := parseSourceLoc(src.Location.Reveal(), s.typ)
		if err != nil {
			s.log.Warn("Parse source location",
				lga.Handle, src.Handle, lga.Scheme, location.Scheme(src.Location.Reveal()), lga.Err, err)
			return nil
		}
		v := du.Path
		if du.RawQuery != "" {
			v += "?" + du.RawQuery
		}
		values = append(values, v)
		return nil
	})
	values = lo.Uniq(values)
	slices.Sort(values)
	return values
}

// Compile-time check that locSuggestions implements driver.Suggestions.
var _ driver.Suggestions = (*locSuggestions)(nil)

// stripSchemeAndUser removes the URL's scheme and user info.
func stripSchemeAndUser(u url.URL) string {
	u.User = nil
	u.Scheme = ""
	s := u.String()
	return strings.TrimPrefix(s, "//")
}
