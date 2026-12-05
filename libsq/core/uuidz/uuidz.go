// Package uuidz contains helpers for UUID text and byte forms. It never
// inspects a UUID's version or variant bits: all 128 bits round-trip.
package uuidz

import (
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Nil is the all-zero UUID in canonical text form.
const Nil = "00000000-0000-0000-0000-000000000000"

// FromBytes returns the canonical lowercase text of b, which must be 16
// bytes in RFC 9562 (big-endian) order.
func FromBytes(b []byte) (string, error) {
	u, err := uuid.FromBytes(b)
	if err != nil {
		return "", errz.Err(err)
	}
	return u.String(), nil
}

// FromMSSQLBytes returns the canonical lowercase text of b, which must be
// 16 bytes in SQL Server UNIQUEIDENTIFIER order: the first three groups
// (bytes 0-3, 4-5, 6-7) are little-endian. The input is not modified.
func FromMSSQLBytes(b []byte) (string, error) {
	if len(b) != 16 {
		return "", errz.Errorf("uuid: invalid byte length %d, want 16", len(b))
	}
	var a [16]byte
	copy(a[:], b)
	a[0], a[1], a[2], a[3] = a[3], a[2], a[1], a[0]
	a[4], a[5] = a[5], a[4]
	a[6], a[7] = a[7], a[6]
	return FromBytes(a[:])
}

// Valid returns true only if s is 8-4-4-4-12 hex digits, in either case.
// Braces, the urn:uuid: prefix and undashed forms are not accepted.
func Valid(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHex(c) {
				return false
			}
		}
	}
	return true
}

// Canonical returns the lowercase form of s, which must satisfy Valid.
func Canonical(s string) (string, error) {
	if !Valid(s) {
		return "", errz.Errorf("uuid: invalid text %q", truncate(s, maxErrTextLen))
	}
	return strings.ToLower(s), nil
}

// maxErrTextLen is the maximum number of runes of an invalid value
// that Canonical includes in its error.
const maxErrTextLen = 40

// truncate returns s, cut to at most n runes and suffixed with "..." if
// it was longer.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "..."
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
