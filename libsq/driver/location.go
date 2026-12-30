package driver

import (
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source"
)

// LocationError returns the error for src if its driver's library can't parse its location:
// "source @h: invalid mysql location", and the reason, if sq can tell. Arg libErr is the library's
// error. It can quote the password, so LocationError doesn't wrap it, or show its text unless that's
// in known. Arg accepts returns true if the library can parse text. It can be called once for each
// param of the location, and must have no side effects. For the reason, see
// location.Loc.InvalidReason.
func LocationError(src *source.Source, libErr error, accepts func(text string) bool, known ...string) error {
	if reason := src.Location.InvalidReason(libErr, accepts, known...); reason != "" {
		return errz.Errorf("source %s: invalid %s location: %s", src.Handle, src.Type(), reason)
	}
	return errz.Errorf("source %s: invalid %s location", src.Handle, src.Type())
}
