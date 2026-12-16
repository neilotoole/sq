package driver

import (
	"errors"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// FeatureUnavailableReason identifies why a feature is unavailable.
type FeatureUnavailableReason string

const (
	// ReasonUnsupported means the DBMS does not support the feature.
	ReasonUnsupported FeatureUnavailableReason = "unsupported"
	// ReasonVersion means the server predates the required version.
	ReasonVersion FeatureUnavailableReason = "version"
	// ReasonMissingExtension means a required extension or plugin is unavailable.
	ReasonMissingExtension FeatureUnavailableReason = "missing_extension"
	// ReasonDisabled means the feature is disabled by configuration.
	ReasonDisabled FeatureUnavailableReason = "disabled"
	// ReasonEdition means the current database edition lacks the feature.
	ReasonEdition FeatureUnavailableReason = "edition"
	// ReasonDriver means the sq driver does not implement the feature.
	ReasonDriver FeatureUnavailableReason = "driver"
)

// FeatureUnavailableError indicates that a feature is unavailable on the
// target source. It matches [errors.ErrUnsupported]. Drivers should return
// it via [errz.Err] only when they can identify the reason.
type FeatureUnavailableError struct {
	// Err is the cause, or nil if detected before execution. Only its
	// errz.HumanReadable message, if any, is included in HumanError.
	Err error

	Driver  drivertype.Type
	Handle  string // Source handle, if known.
	Feature string // For example, "SELECT aliases in HAVING".
	Reason  FeatureUnavailableReason

	// DBMS is the product name, e.g. "MariaDB" for a MySQL driver.
	DBMS string
	// DBSemver is the actual version from SQLDriver.DBSemver, if known.
	DBSemver string
	// MinDBSemver is the minimum canonical semver for ReasonVersion.
	MinDBSemver string
	// Extension names the extension or plugin for ReasonMissingExtension.
	Extension string
}

// Unwrap returns the underlying error, if any.
func (e *FeatureUnavailableError) Unwrap() error { return e.Err }

// Is matches errors.ErrUnsupported.
func (e *FeatureUnavailableError) Is(target error) bool { return target == errors.ErrUnsupported }

// Error includes the full diagnostic from the driver.
func (e *FeatureUnavailableError) Error() string {
	msg := e.description()
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

// HumanError implements [errz.HumanReadable].
func (e *FeatureUnavailableError) HumanError() string {
	msg := e.description()
	if cause, ok := errors.AsType[errz.HumanReadable](e.Err); ok {
		msg += "\n" + cause.HumanError()
	}
	return msg
}

func (e *FeatureUnavailableError) description() string {
	subject := e.Feature
	if e.Handle != "" {
		subject = e.Handle + ": " + subject
	}
	product := e.DBMS
	if product == "" {
		product = e.Driver.String()
	}
	server := product
	if e.DBSemver != "" {
		server += " " + strings.TrimPrefix(e.DBSemver, "v")
	}

	switch e.Reason {
	case ReasonVersion:
		if e.MinDBSemver != "" {
			msg := subject + ": requires " + product + " " + strings.TrimPrefix(e.MinDBSemver, "v") + " or later"
			if e.DBSemver != "" {
				msg += " (running " + server + ")"
			}
			return msg
		}
	case ReasonMissingExtension:
		if e.Extension != "" {
			return subject + ": extension " + e.Extension + " is unavailable on " + server
		}
	case ReasonDisabled:
		return subject + ": disabled on " + server
	case ReasonEdition:
		return subject + ": unavailable in this edition of " + server
	case ReasonDriver:
		return subject + ": unsupported by the sq " + e.Driver.String() + " driver"
	case ReasonUnsupported:
		return subject + ": unsupported on " + server
	}
	return subject + ": unavailable on " + server
}
