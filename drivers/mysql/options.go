package mysql

import (
	"net/url"
	"strconv"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
)

// Values of OptTinyint1As.
const (
	// Tinyint1AsBool reads a signed TINYINT(1) column as kind bool.
	Tinyint1AsBool = "bool"

	// Tinyint1AsInt reads a signed TINYINT(1) column as kind int.
	Tinyint1AsInt = "int"
)

// optTinyint1AsKey is OptTinyint1As's key.
const optTinyint1AsKey = "driver.mysql.tinyint1-as"

// tinyInt1IsBoolParam is the go-sql-driver/mysql DSN parameter that reads a
// signed TINYINT(1) column as bool.
const tinyInt1IsBoolParam = "tinyInt1IsBool"

// OptTinyint1As sets how a signed TINYINT(1) column is read, in query
// results and in sq inspect alike: as kind bool (Tinyint1AsBool, the
// default) or as kind int (Tinyint1AsInt). MySQL stores BOOLEAN as
// TINYINT(1). TINYINT(1) UNSIGNED and TINYINT(1) ZEROFILL columns are always
// kind int. If the option is set, at any level, it overrides a tinyInt1IsBool
// parameter in the source location. See #1365 (D17).
var OptTinyint1As = options.NewString(
	optTinyint1AsKey,
	nil,
	Tinyint1AsBool,
	validTinyint1As,
	"How a signed TINYINT(1) column is read (bool or int)",
	`How a signed TINYINT(1) column is read. MySQL stores BOOLEAN as TINYINT(1).
bool: kind bool, and any non-zero value is true (as JDBC does). int: kind int.
Default: bool. If this option is set, it overrides a tinyInt1IsBool parameter
in the source location.`,
	options.TagSource,
	"mysql",
)

// Tinyint1AsValues returns the values OptTinyint1As accepts.
func Tinyint1AsValues() []string {
	return []string{Tinyint1AsBool, Tinyint1AsInt}
}

// validTinyint1As returns an error if s isn't a value of OptTinyint1As.
func validTinyint1As(s string) error {
	switch s {
	case Tinyint1AsBool, Tinyint1AsInt:
		return nil
	default:
		return errz.Errorf("option {%s} allows only %q or %q", optTinyint1AsKey, Tinyint1AsBool, Tinyint1AsInt)
	}
}

// tinyInt1Bool reports whether a signed TINYINT(1) column is read as bool,
// for source src and options o: from OptTinyint1As if o sets
// it, at any level, else from the location's tinyInt1IsBool parameter, else
// true, OptTinyint1As's default. A null value in o, as from a hand-edited
// config, counts as not set. o is already merged, so a null at one level hides
// a value set at a lower level. An invalid OptTinyint1As value, or an invalid
// tinyInt1IsBool parameter, is an error.
func tinyInt1Bool(src *source.Source, o options.Options) (bool, error) {
	if OptTinyint1As.IsSet(o) && o[OptTinyint1As.Key()] != nil {
		if _, err := OptTinyint1As.Process(o); err != nil {
			return false, err
		}
		return OptTinyint1As.Get(o) == Tinyint1AsBool, nil
	}

	b, err := tinyInt1Param(src.Location.Reveal())
	if err != nil {
		return false, locationError(src, err)
	}
	return b, nil
}

// tinyInt1Param returns the value of the tinyInt1IsBool parameter in loc, the
// text of a location, or true if there's none. The error can quote loc.
func tinyInt1Param(loc string) (bool, error) {
	u, err := url.Parse(loc)
	if err != nil {
		return false, errz.Err(err)
	}
	// go-sql-driver applies each parameter in turn, so the last of several
	// wins.
	vals := u.Query()[tinyInt1IsBoolParam]
	if len(vals) == 0 || vals[len(vals)-1] == "" {
		return true, nil
	}
	b, err := strconv.ParseBool(vals[len(vals)-1])
	return b, errz.Err(err)
}
