package uuidz_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/uuidz"
)

const (
	asym      = "01234567-89ab-cdef-0123-456789abcdef"
	maxUUID   = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	v7UUID    = "01890a5d-ac96-774b-bcce-b302099a8057"
	msVariant = "6ba7b810-9dad-11d1-c0b4-00c04fd430c8"
)

func TestFromBytes(t *testing.T) {
	asymBytes := []byte{
		0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef,
		0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef,
	}
	ff := make([]byte, 16)
	for i := range ff {
		ff[i] = 0xff
	}

	testCases := map[string][]byte{
		asym:      asymBytes,
		uuidz.Nil: make([]byte, 16),
		maxUUID:   ff,
	}
	for _, s := range []string{v7UUID, msVariant} {
		u := uuid.MustParse(s)
		testCases[s] = u[:]
	}

	for want, b := range testCases {
		t.Run(want, func(t *testing.T) {
			got, err := uuidz.FromBytes(b)
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}

	for _, n := range []int{0, 15, 17} {
		_, err := uuidz.FromBytes(make([]byte, n))
		require.Error(t, err)
	}
}

func TestFromMSSQLBytes(t *testing.T) {
	b := []byte{
		0x67, 0x45, 0x23, 0x01, 0xab, 0x89, 0xef, 0xcd,
		0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef,
	}
	orig := append([]byte(nil), b...)
	got, err := uuidz.FromMSSQLBytes(b)
	require.NoError(t, err)
	require.Equal(t, asym, got)
	require.Equal(t, orig, b, "input must not be mutated")

	got, err = uuidz.FromMSSQLBytes(make([]byte, 16))
	require.NoError(t, err)
	require.Equal(t, uuidz.Nil, got)

	for _, n := range []int{0, 15, 17} {
		_, err = uuidz.FromMSSQLBytes(make([]byte, n))
		require.Error(t, err)
	}
}

func TestValidAndCanonical(t *testing.T) {
	valid := []string{
		asym, strings.ToUpper(asym), "01234567-89AB-cdef-0123-456789ABcdef",
		uuidz.Nil, maxUUID, v7UUID, msVariant,
	}
	for _, s := range valid {
		require.True(t, uuidz.Valid(s), s)
		got, err := uuidz.Canonical(s)
		require.NoError(t, err)
		require.Equal(t, strings.ToLower(s), got)
	}

	invalid := []string{
		"",
		"{" + asym + "}",
		"urn:uuid:" + asym,
		"0123456789abcdef0123456789abcdef",
		"01234567-89ab-cdef-0123-456789abcdeg",
		asym[:35],
		asym + "0",
		"0123456-789ab-cdef-0123-456789abcdef",
		"01234567-89abc-def-0123-456789abcdef",
		"01234567_89ab_cdef_0123_456789abcdef",
	}
	for _, s := range invalid {
		require.False(t, uuidz.Valid(s), s)
		_, err := uuidz.Canonical(s)
		require.Error(t, err, s)
	}
}

func TestCanonical_ErrorTruncatesLongValue(t *testing.T) {
	long := strings.Repeat("x", 500)
	_, err := uuidz.Canonical(long)
	require.Error(t, err)
	require.Contains(t, err.Error(), strings.Repeat("x", 40)+`..."`)
	require.NotContains(t, err.Error(), strings.Repeat("x", 41))

	// A value at or under the limit is quoted in full.
	_, err = uuidz.Canonical("N/A")
	require.EqualError(t, err, `uuid: invalid text "N/A"`)
}
