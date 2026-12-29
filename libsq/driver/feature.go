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
	// ReasonDBMS means the DBMS does not support the feature.
	ReasonDBMS FeatureUnavailableReason = "dbms"
	// ReasonVersion means the server version is outside the supported range.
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
	// MinDBSemver and MaxDBSemver bound the supported versions for
	// ReasonVersion. The minimum is inclusive and the maximum exclusive.
	// Each is a canonical semver or empty for an unbounded end.
	MinDBSemver string
	MaxDBSemver string
	// Extension names the extension or plugin for ReasonMissingExtension.
	Extension string
	// Option is the key of the sq option that disables the feature, for
	// ReasonDisabled. It's empty if the server's configuration disables it.
	Option string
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
	var prefix string
	if e.Handle != "" {
		prefix = e.Handle + ": "
	}
	subject := prefix + e.Feature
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
		minVer := strings.TrimPrefix(e.MinDBSemver, "v")
		maxVer := strings.TrimPrefix(e.MaxDBSemver, "v")
		msg := subject + ": requires " + product
		switch {
		case minVer != "" && maxVer != "":
			msg += " " + minVer + " or later, but before " + maxVer
		case minVer != "":
			msg += " " + minVer + " or later"
		case maxVer != "":
			msg += " before " + maxVer
		default:
			return subject + ": unavailable on " + server
		}
		if e.DBSemver != "" {
			msg += " (running " + server + ")"
		}
		return msg
	case ReasonMissingExtension:
		if e.Extension != "" {
			return subject + ": extension " + e.Extension + " is unavailable on " + server
		}
	case ReasonDisabled:
		if e.Option != "" {
			return subject + ": disabled by option " + e.Option
		}
		return subject + ": disabled on " + server
	case ReasonEdition:
		return subject + ": unavailable in this edition of " + server
	case ReasonDriver:
		if e.Feature == featureWrites {
			return prefix + "driver {" + e.Driver.String() + "} is read-only"
		}
		return subject + ": unsupported by the sq " + e.Driver.String() + " driver"
	case ReasonDBMS:
		return subject + ": unsupported on " + server
	}
	return subject + ": unavailable on " + server
}

const featureWrites = "writes"

// CheckWritable returns a [FeatureUnavailableError] if the driver is
// read-only. It checks only driver metadata, without opening the source.
func (md Metadata) CheckWritable(handle string) error {
	if !md.ReadOnly {
		return nil
	}
	return errz.Err(&FeatureUnavailableError{
		Driver:  md.Type,
		Handle:  handle,
		Feature: featureWrites,
		Reason:  ReasonDriver,
	})
}
