package dbxfixture

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// fixtureVersion is mixed into the fixture hash. Bump it whenever the build
// logic changes in a way that changes the built catalog (batching,
// namespace handling, the stages), so that a pinned catalog built by older
// code is detected as stale, as a change to the SQL files is.
const fixtureVersion = 1

// markerState is a fixture catalog's state, as recorded in its comment.
type markerState int

const (
	// markerNone means the comment is not one of the fixture's marker
	// forms: the catalog is not the fixture's.
	markerNone markerState = iota

	// markerBuilding means a build started and has not finished.
	markerBuilding

	// markerComplete means every build stage finished.
	markerComplete
)

// marker is a parsed fixture catalog comment.
type marker struct {
	// since is when the build started; set for markerBuilding.
	since time.Time

	// hash is the fixture hash the catalog was built from; set for
	// markerComplete.
	hash  string
	state markerState
}

const markerPrefix = "sq test fixture: "

var (
	buildingRe = regexp.MustCompile(`^sq test fixture: building since=(\d{1,19})$`)
	completeRe = regexp.MustCompile(`^sq test fixture: complete sha256=([0-9a-f]{8})$`)
)

// parseMarker parses a catalog comment. Anything other than an exact marker
// form gives a marker with state markerNone.
func parseMarker(comment string) marker {
	if m := buildingRe.FindStringSubmatch(comment); m != nil {
		secs, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return marker{}
		}
		return marker{state: markerBuilding, since: time.Unix(secs, 0).UTC()}
	}
	if m := completeRe.FindStringSubmatch(comment); m != nil {
		return marker{state: markerComplete, hash: m[1]}
	}
	return marker{}
}

// buildingComment returns the comment for a catalog whose build started at
// since.
func buildingComment(since time.Time) string {
	return markerPrefix + "building since=" + strconv.FormatInt(since.Unix(), 10)
}

// completeComment returns the comment for a catalog fully built from the
// fixture with the given hash.
func completeComment(hash string) string {
	return markerPrefix + "complete sha256=" + hash
}

// sqlHash returns the first 8 hex characters of a SHA-256 over version,
// then the named files of fsys in sorted name order, each as its name, a
// NUL byte, then its contents.
func sqlHash(version int, fsys fs.FS, names []string) (string, error) {
	sorted := slices.Clone(names)
	slices.Sort(sorted)

	h := sha256.New()
	_, _ = h.Write([]byte("fixtureVersion=" + strconv.Itoa(version) + "\x00"))
	for _, name := range sorted {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return "", errz.Wrapf(err, "read fixture file {%s}", name)
		}
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:8], nil
}
