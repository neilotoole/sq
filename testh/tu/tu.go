// Package tu contains basic generic test utilities.
package tu

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	cp "github.com/otiai10/copy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/testh/proj"
)

// StructFieldValue extracts the value of fieldName from arg strct.
// If strct is nil, nil is returned.
// The function will panic if strct is not a struct (or pointer to struct), or if
// the struct does not have fieldName. The returned value may be nil if the
// field is a pointer and is nil.
//
// Note that this function uses reflection, and may panic. It is only
// to be used by test code.
//
// See also: SliceFieldValues, SliceFieldKeyValues.
func StructFieldValue(fieldName string, strct any) any {
	if strct == nil {
		return nil
	}

	// zv is the zero value of reflect.Value, which can be returned by FieldByName
	zv := reflect.Value{}

	e := reflect.Indirect(reflect.ValueOf(strct))
	if e.Kind() != reflect.Struct {
		panic(fmt.Sprintf("strct expected to be struct but was %s", e.Kind()))
	}

	f := e.FieldByName(fieldName)
	if f == zv { //nolint:govet
		// According to govet:
		//
		//   reflectvaluecompare: avoid using == with reflect.Value
		//
		// Maybe we should be using f.IsZero instead?

		panic(fmt.Sprintf("struct (%T) does not have field {%s}", strct, fieldName))
	}
	fieldValue := f.Interface()
	return fieldValue
}

// SliceFieldValues takes a slice of structs, and returns a slice
// containing the value of fieldName for each element of slice.
//
// Note that slice can be []interface{}, or a typed slice (e.g. []*Person).
// If slice is nil, nil is returned. If slice has len zero, an empty slice
// is returned. The function panics if slice is not a slice, or if any element
// of slice is not a struct (excepting nil elements).
//
// Note that this function uses reflection, and may panic. It is only
// to be used by test code.
//
// See also: StructFieldValue, SliceFieldKeyValues.
func SliceFieldValues(fieldName string, slice any) []any {
	if slice == nil {
		return nil
	}

	s := reflect.ValueOf(slice)
	if s.Kind() != reflect.Slice {
		panic(fmt.Sprintf("arg slice expected to be a slice, but was {%T}", slice))
	}

	iSlice := AnySlice(slice)
	retVals := make([]any, len(iSlice))

	for i := range iSlice {
		retVals[i] = StructFieldValue(fieldName, iSlice[i])
	}

	return retVals
}

// SliceFieldKeyValues is similar to SliceFieldValues, but instead of
// returning a slice of field values, it returns a map containing two
// field values, a "key" and a "value". For example:
//
//	persons := []*person{
//	  {Name: "Alice", Age: 42},
//	  {Name: "Bob", Age: 27},
//	}
//
//	m := SliceFieldKeyValues("Name", "Age", persons)
//	// map[Alice:42 Bob:27]
//
// Note that this function uses reflection, and may panic. It is only
// to be used by test code.
//
// See also: StructFieldValue, SliceFieldValues.
func SliceFieldKeyValues(keyFieldName, valFieldName string, slice any) map[any]any {
	if slice == nil {
		return nil
	}

	s := reflect.ValueOf(slice)
	if s.Kind() != reflect.Slice {
		panic(fmt.Sprintf("arg slice expected to be a slice, but was {%T}", slice))
	}

	iSlice := AnySlice(slice)
	m := make(map[any]any, len(iSlice))

	for i := range iSlice {
		key := StructFieldValue(keyFieldName, iSlice[i])
		val := StructFieldValue(valFieldName, iSlice[i])

		m[key] = val
	}

	return m
}

// AnySlice converts a typed slice (such as []string) to []any.
// If slice is already of type []any, it is returned unmodified.
// Otherwise a new []any is constructed. If slice is nil, nil is
// returned. The function panics if slice is not a slice.
//
// Note that this function uses reflection, and may panic. It is only
// to be used by test code.
//
// REVISIT: This function predates generics. It can probably be
// removed, or at a minimum, moved to pkg loz.
func AnySlice(slice any) []any {
	if slice == nil {
		return nil
	}

	// If it's already an []interface{}, then just return
	if iSlice, ok := slice.([]any); ok {
		return iSlice
	}

	s := reflect.ValueOf(slice)
	if s.Kind() != reflect.Slice {
		panic(fmt.Sprintf("arg slice expected to be a slice, but was {%T}", slice))
	}

	// Keep the distinction between nil and empty slice input
	if s.IsNil() {
		return nil
	}

	ret := make([]any, s.Len())

	for i := 0; i < s.Len(); i++ {
		ret[i] = s.Index(i).Interface()
	}

	return ret
}

// Name is a convenience function for building a test name to
// pass to t.Run.
//
//	t.Run(testh.Name("my_test", 1), func(t *testing.T) {
//
// The most common usage is with test names that are file
// paths.
//
//	testh.Name("path/to/file") --> "path_to_file"
//
// Any element of arg that prints to empty string is skipped.
func Name(args ...any) string {
	var parts []string
	var s string
	for _, a := range args {
		v := stringz.Val(a)
		s = fmt.Sprintf("%v", v)
		if s == "" {
			continue
		}

		s = strings.ReplaceAll(s, "/", "_")
		s = strings.ReplaceAll(s, ":", "_")
		s = strings.ReplaceAll(s, `\`, "_")
		s = stringz.SanitizeFilename(s)
		s = stringz.EllipsifyASCII(s, 28) // we don't want it to be too long
		parts = append(parts, s)
	}

	s = strings.Join(parts, "_")
	if s == "" {
		return "empty"
	}

	return s
}

// AssertCompareFunc matches several of the testify/require funcs.
// It can be used to choose assertion comparison funcs in test cases.
type AssertCompareFunc func(require.TestingT, any, any, ...any)

// Verify that a sample of the require funcs match AssertCompareFunc.
var (
	_ AssertCompareFunc = require.Equal
	_ AssertCompareFunc = require.GreaterOrEqual
	_ AssertCompareFunc = require.Greater
)

// RequireNoTake fails if a value is taken from c.
func RequireNoTake[C any](tb testing.TB, c <-chan C, msgAndArgs ...any) {
	tb.Helper()
	select {
	case <-c:
		require.Fail(tb, "unexpected take from channel", msgAndArgs...)
	default:
	}
}

// RequireTake fails if a value is not taken from c.
func RequireTake[C any](tb testing.TB, c <-chan C, msgAndArgs ...any) {
	tb.Helper()
	select {
	case <-c:
	default:
		require.Fail(tb, "unexpected failure to take from channel", msgAndArgs...)
	}
}

// DirCopy copies the contents of sourceDir to a temp dir.
func DirCopy(tb testing.TB, sourceDir string) (tmpDir string) {
	tb.Helper()

	tmpDir = TempDir(tb)
	err := cp.Copy(sourceDir, tmpDir)
	require.NoError(tb, err)
	tb.Logf("Copied %s -> %s", sourceDir, tmpDir)
	return tmpDir
}

// sanitizeTestName sanitizes a test name. This impl is copied
// from testing.T.TempDir.
func sanitizeTestName(name string) string { //nolint:unused
	// Drop unusual characters (such as path separators or
	// characters interacting with globs) from the directory name to
	// avoid surprising os.MkdirTemp behavior.
	mapper := func(r rune) rune {
		if r < utf8.RuneSelf {
			const allowed = "!#$%&()+,-.=@^_{}~ "
			if '0' <= r && r <= '9' ||
				'a' <= r && r <= 'z' ||
				'A' <= r && r <= 'Z' {
				return r
			}
			if strings.ContainsRune(allowed, r) {
				return r
			}
		} else if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return r
		}
		return -1
	}
	pattern := strings.Map(mapper, name)
	return pattern
}

// Writer returns an io.Writer whose Write method invokes tb.Log.
// A newline is prepended to the log output.
func Writer(tb testing.TB) io.Writer { //nolint:thelper
	return &tWriter{tb}
}

var _ io.Writer = (*tWriter)(nil)

type tWriter struct {
	t testing.TB
}

func (t *tWriter) Write(p []byte) (n int, err error) {
	if len(p) == 0 {
		return 0, nil
	}

	t.t.Helper()
	t.t.Log("\n" + string(p))
	return len(p), nil
}

// Chdir changes the working directory to dir, or if dir is empty,
// to a temp dir. On test conclusion, the original working dir is restored,
// and the temp dir deleted (if applicable). The absolute path
// of the changed working dir is returned.
func Chdir(tb testing.TB, dir string) (absDir string) {
	tb.Helper()
	origDir, err := os.Getwd()
	require.NoError(tb, err)

	if filepath.IsAbs(dir) {
		absDir = dir
	} else {
		absDir, err = filepath.Abs(dir)
		require.NoError(tb, err)
	}

	if dir == "" {
		tmpDir := TempDir(tb)
		tb.Cleanup(func() {
			_ = os.Remove(tmpDir)
		})
		dir = tmpDir
	}

	require.NoError(tb, os.Chdir(dir))
	tb.Cleanup(func() {
		_ = os.Chdir(origDir)
	})

	return absDir
}

// WriteTemp writes b to a temporary file. The pattern arg
// is used to generate the file name, per os.CreateTemp.
// If cleanup is true, the file is deleted on test cleanup.
func WriteTemp(tb testing.TB, pattern string, b []byte, cleanup bool) (fpath string) {
	tb.Helper()
	f, err := os.CreateTemp("", pattern)
	require.NoError(tb, err)

	written, err := f.Write(b)
	require.NoError(tb, err)
	fpath = f.Name()
	require.NoError(tb, f.Close())

	tb.Logf("Wrote %d bytes to: %s", written, fpath)

	if cleanup {
		tb.Cleanup(func() {
			assert.NoError(tb, os.Remove(fpath))
		})
	}
	return fpath
}

// MustAbsFilepath invokes filepath.Join on elems, and then filepath.Abs
// on the result. It panics on error.
func MustAbsFilepath(elems ...string) string {
	fp := filepath.Join(elems...)
	s, err := filepath.Abs(fp)
	if err != nil {
		panic(err)
	}
	return s
}

// MustStat invokes os.Stat on fp, and fails t on error.
func MustStat(tb testing.TB, fp string) os.FileInfo {
	tb.Helper()
	fi, err := os.Stat(fp)
	require.NoError(tb, err)
	return fi
}

func randString() string {
	b := make([]byte, 128)
	_, _ = rand.Read(b)
	cs := crc32.ChecksumIEEE(b)
	return fmt.Sprintf("%x", cs) //nolint:perfsprint
}

var dirCount = &atomic.Int64{}

// tempDirs maps each test to the dirs that TempDir created for it. A key is
// present from when the test's removal cleanup is registered until that
// cleanup runs. Guarded by tempDirsMu.
var (
	tempDirsMu sync.Mutex
	tempDirs   = map[testing.TB][]string{}
)

// TempDir is the standard means for obtaining a temp dir for tests.
// A new, unique temp dir is returned on each call. If arg subs is
// non-empty, that sub-directory structure is created within the
// parent temp dir. The returned value is an absolute path of
// the form:
//
//	# tu.TempDir(t):
//	/var/folders/68/qthw...0gn/T/sq/test/testh/tu/TestTempDir/69226/2_1706579687990637_f8f226d0
//
//	# tu.TempDir(t, "foo", "bar"):
//	/var/folders/68/qthw...0gn/T/sq/test/testh/tu/TestTempDir/69226/3_1706579687990706_efb99710/foo/bar
//
// The returned dir is a subdir of the dir named by envar GOTMPDIR if it's set
// (as with testing.T.TempDir), or else of os.TempDir(). It includes the package path
// and test name (sanitized), as well as the pid, created dir count, timestamp,
// and random value. We use this structure to make it easier to identify the
// calling test when debugging. The dir is created with perms 0777.
//
// To bound the path's length, the test name is cut to its first 64 chars (as
// testing.T.TempDir does), and when the working dir is outside the project
// tree (for example, a test has chdir'd into a temp dir), the package path is
// replaced by "_outside". SQLite and DuckDB open files through their own C
// code, which on Windows may not handle paths longer than 260 chars.
//
// If the test passes, the dir (including any subs) is removed via tb.Cleanup.
// If the test fails, the dir is kept for inspection, and the <pid> dir
// containing it is logged. All of tb's temp dirs are removed by a single
// cleanup, registered by tb's first call to TempDir, or earlier via
// RegisterTempDirCleanup.
// Cleanups run in reverse registration order, so a cleanup that closes files
// inside the dir must be registered after that point: on Windows, an open
// file blocks removal, which fails the test.
func TempDir(tb testing.TB, subs ...string) string {
	tb.Helper()

	dir, err := os.Getwd()
	require.NoError(tb, err)
	dir = sanitizeCwdSegment(dir, proj.Dir())

	callDir := filepath.Join(
		cmp.Or(os.Getenv("GOTMPDIR"), os.TempDir()),
		"sq",
		"test",
		dir,
		tempDirNameSegment(tb.Name()),
		strconv.Itoa(os.Getpid()),
		fmt.Sprintf(
			"%d_%d_%s",
			dirCount.Add(1),
			time.Now().UnixMicro(),
			randString(),
		),
	)

	// Track the dir before creating it, so that a partially created dir is
	// still removed.
	trackTempDir(tb, callDir)

	fp := callDir
	for _, sub := range subs {
		fp = filepath.Join(fp, sub)
	}

	// gosec G703 flags GOTMPDIR flowing into fp. It's the developer's own
	// setting, which testing.T.TempDir also honors.
	if err = os.MkdirAll(fp, 0o777); err != nil { //nolint:gosec // G703, see above.
		// A test whose sanitized name collides with tb's shares the <pid>
		// parent dir, and its cleanup removes that dir when empty (see
		// removeTempDirs). One retry covers that race.
		err = os.MkdirAll(fp, 0o777) //nolint:gosec // G703, see above.
	}
	require.NoError(tb, err)
	return fp
}

// RegisterTempDirCleanup registers, via tb.Cleanup, the removal of the dirs
// that TempDir creates for tb, if that isn't already registered. TempDir
// registers it on tb's first call. But cleanups run in reverse registration
// order, so call RegisterTempDirCleanup first when a cleanup that closes files
// inside tb's temp dirs is registered before tb's first TempDir call. For
// example, testh.New calls it before registering Helper.Close. Subsequent
// calls are no-ops until that cleanup runs; a call made after it has run
// registers a new one.
func RegisterTempDirCleanup(tb testing.TB) {
	tb.Helper()
	tempDirsMu.Lock()
	defer tempDirsMu.Unlock()
	registerTempDirCleanupLocked(tb)
}

// registerTempDirCleanupLocked is RegisterTempDirCleanup for a caller that
// holds tempDirsMu.
func registerTempDirCleanupLocked(tb testing.TB) {
	tb.Helper()
	if _, ok := tempDirs[tb]; ok {
		return
	}
	tempDirs[tb] = nil
	tb.Cleanup(func() { removeTempDirs(tb) })
}

// trackTempDir records dir as one of tb's temp dirs, registering tb's
// removal cleanup if needed.
func trackTempDir(tb testing.TB, dir string) {
	tb.Helper()
	tempDirsMu.Lock()
	defer tempDirsMu.Unlock()
	registerTempDirCleanupLocked(tb)
	tempDirs[tb] = append(tempDirs[tb], dir)
}

// removeTempDirs is tb's temp dir removal cleanup. If tb failed, the dirs
// are kept, and their parent dirs are logged. Otherwise the dirs are removed,
// failing tb on error, and each parent dir is removed if empty.
func removeTempDirs(tb testing.TB) {
	tb.Helper()
	tempDirsMu.Lock()
	dirs := tempDirs[tb]
	delete(tempDirs, tb)
	tempDirsMu.Unlock()

	// A parent is a <pid> dir. There's usually one, but a test that changes
	// its working dir between TempDir calls has more.
	var parents []string
	for _, dir := range dirs {
		if parent := filepath.Dir(dir); !slices.Contains(parents, parent) {
			parents = append(parents, parent)
		}
	}

	if tb.Failed() {
		for _, parent := range parents {
			tb.Logf("temp dirs kept for failed test: %s", parent)
		}
		return
	}

	var keepParents []string
	for _, dir := range dirs {
		if err := RemoveAll(dir); err != nil {
			tb.Errorf("remove temp dir %s: %v", dir, err)
			keepParents = append(keepParents, filepath.Dir(dir))
		}
	}

	for _, parent := range parents {
		if !slices.Contains(keepParents, parent) {
			// Fails harmlessly if the dir isn't empty, for example when it's
			// shared with a test whose sanitized name collides with tb's.
			_ = os.Remove(parent)
		}
	}
}

// RemoveAll is os.RemoveAll, except that on Windows it retries a failure for
// up to about two seconds before returning the last error. Windows can't
// delete an open file, and a handle can stay open briefly after a test closes
// it, or while antivirus or indexing software scans the file. This is modeled
// on the removeAll func in Go's testing package, but retries any error rather
// than only specific error codes. TempDir's cleanup uses it, and so can a test
// helper that manages its own dirs outside TempDir.
func RemoveAll(path string) error {
	err := os.RemoveAll(path)
	if err == nil || !isWindows {
		return err
	}

	const (
		timeout  = 2 * time.Second
		maxSleep = 250 * time.Millisecond
	)
	start := time.Now()
	for sleep := time.Millisecond; time.Since(start)+sleep < timeout; sleep = min(sleep*2, maxSleep) {
		time.Sleep(sleep)
		if err = os.RemoveAll(path); err == nil {
			return nil
		}
	}
	return err
}

// outsideCwdSegment is the segment sanitizeCwdSegment returns for a working
// dir outside the project tree.
const outsideCwdSegment = "_outside"

// sanitizeCwdSegment reduces dir (a working directory) to a path segment safe to
// nest under a temp dir. When dir is inside the project tree, the segment is
// dir's path relative to projDir, for example "drivers/sqlite3". Otherwise,
// e.g. when a test has chdir'd into a temp dir outside the project tree, the
// segment is outsideCwdSegment. Nesting the whole absolute dir would lengthen
// the path by that much, and an absolute dir could inject an illegal drive
// component like "...\sq\test\C:" into the joined path (gh #797).
func sanitizeCwdSegment(dir, projDir string) string {
	rel, ok := strings.CutPrefix(dir, projDir)
	if !ok || (rel != "" && rel[0] != '/' && rel[0] != '\\') {
		// Not projDir, nor a path inside it: a sibling such as
		// "<projDir>-other" shares the prefix but isn't inside.
		return outsideCwdSegment
	}
	return strings.TrimLeft(rel, `/\`)
}

// maxTempDirNameLen is the most bytes of a test's name that TempDir includes
// in the path. testing.T.TempDir uses the same limit.
const maxTempDirNameLen = 64

// tempDirNameSegment returns the path segment for TempDir that identifies the
// test named name: name, sanitized for use as a filename, and cut to
// maxTempDirNameLen bytes. Trailing dots and spaces are trimmed, as Windows
// strips them from file names.
func tempDirNameSegment(name string) string {
	seg := stringz.SanitizeFilename(name)
	// The sanitized name is ASCII, so cutting at a byte offset can't split
	// a rune.
	seg = seg[:min(len(seg), maxTempDirNameLen)]
	seg = strings.TrimRight(seg, ". ")
	if seg == "" {
		return "_"
	}
	return seg
}

// IsolatePostgres hides the developer's Postgres settings from pgx until the test ends, because
// they can change how a location is read. It unsets each envar that pgx reads, such as PGSSLMODE.
// It also makes the home directory an empty temp dir, because pgx reads files there, such as
// ".pgpass" and ".postgresql/root.crt".
func IsolatePostgres(tb testing.TB) {
	tb.Helper()
	for _, kv := range os.Environ() {
		// On Windows, case doesn't matter in the name of an envar.
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(strings.ToUpper(name), "PG") {
			tb.Setenv(name, "") // Restores the envar when the test ends.
			require.NoError(tb, os.Unsetenv(name))
		}
	}
	home := TempDir(tb)
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA"} { // The last two are for Windows.
		tb.Setenv(name, home)
	}
}

// TempFile returns the path to a temp file with the given name, in a unique
// temp dir obtained from TempDir, which also governs the dir's removal. The
// file is not created.
func TempFile(tb testing.TB, name string) string {
	tb.Helper()
	fp := filepath.Join(TempDir(tb), name)
	return fp
}

// ReadFileToString invokes ioz.ReadFileToString, failing t if
// an error occurs.
func ReadFileToString(tb testing.TB, name string) string {
	tb.Helper()
	s, err := ioz.ReadFileToString(name)
	require.NoError(tb, err)
	return s
}

// ReadToString reads all bytes from r and returns them as a string.
// If r is an io.Closer, it is closed.
func ReadToString(tb testing.TB, r io.Reader) string {
	tb.Helper()
	b, err := io.ReadAll(r)
	require.NoError(tb, err)
	if r, ok := r.(io.Closer); ok {
		require.NoError(tb, r.Close())
	}
	return string(b)
}

// OpenFileCount is a debugging function that returns the count
// of open file handles for the current process via shelling out
// to lsof. On the master branch, OpenFileCount probably should never
// be called; it's a debugging function for use during development.
//
// If arg log is true, the output of lsof is logged.
//
// This function is skipped on Windows.
func OpenFileCount(tb testing.TB, log bool, label string) int {
	tb.Helper()
	count, out := doOpenFileCount(tb)
	var msg string

	if label != "" {
		msg = "\n\n" + strings.Repeat("=", 40) + "\n" +
			label + "\n" + strings.Repeat("=", 40) + "\n\n"
	}

	msg += fmt.Sprintf("Open files for pid [%d]: %d", os.Getpid(), count)
	if log {
		msg += "\n\n" + out
	}
	tb.Log(msg)
	return count
}

func doOpenFileCount(tb testing.TB) (count int, out string) {
	tb.Helper()
	SkipWindows(tb, "OpenFileCount not implemented on Windows")

	c := fmt.Sprintf("lsof -p %v", os.Getpid())
	b, err := exec.CommandContext(context.Background(), "/bin/sh", "-c", c).Output()
	require.NoError(tb, err)
	lines := strings.Split(string(b), "\n")
	count = len(lines) - 1
	return count, string(b)
}

// DiffOpenFileCount is a debugging function that compares the
// open file count at the start of the test with the count at
// the end of the test (via t.Cleanup). This function is skipped on Windows.
func DiffOpenFileCount(tb testing.TB, log bool) {
	tb.Helper()
	openingCount, openingOut := doOpenFileCount(tb)
	if log {
		tb.Logf("START: Open files for pid [%d]: %d\n\n%s", os.Getpid(), openingCount, openingOut)
	}
	tb.Cleanup(func() {
		closingCount, closingOut := doOpenFileCount(tb)
		if log {
			tb.Logf("END: Open files for pid [%d]: %d\n\n%s", os.Getpid(), closingCount, closingOut)
		}
		if openingCount != closingCount {
			tb.Logf("Open file count changed from %d to %d", openingCount, closingCount)
		} else {
			tb.Logf("Open file count unchanged: %d", openingCount)
		}
	})
}

// UseProxy sets HTTP_PROXY and HTTPS_PROXY to localhost:9001.
func UseProxy(tb testing.TB) {
	tb.Helper()
	tb.Setenv("HTTP_PROXY", "http://localhost:9001")
	tb.Setenv("HTTPS_PROXY", "http://localhost:9001")
}

// GenerateBinaryFile generates a random binary file of size bytes in dir.
// It returns the filepath ("dir/RANDOM_NAME"). The file is closed after
// writing. If clean is true, the file is removed on test cleanup. Otherwise,
// the caller is responsible for removing the file if desired.
func GenerateBinaryFile(tb testing.TB, dir string, size int64, clean bool) (fp string) {
	tb.Helper()

	fp = filepath.Join(dir, stringz.SanitizeFilename(tb.Name())+"."+stringz.Uniq8()+".random.binary")
	abs, err := filepath.Abs(fp)
	require.NoError(tb, err)

	f, err := os.Create(fp)
	require.NoError(tb, err)
	defer func() { require.NoError(tb, f.Close()) }()

	_, err = io.CopyN(f, rand.Reader, size)
	require.NoError(tb, err)

	if clean {
		tb.Cleanup(func() {
			require.NoError(tb, os.Remove(abs))
		})
	}

	tb.Logf("Generated %d bytes random binary file: %s", size, abs)
	return fp
}

// MakeDirReadOnly makes dir read-only until test tb ends, so that files can't be
// created in it. It skips the test on Windows, and for root, because dir
// permissions don't prevent that there.
func MakeDirReadOnly(tb testing.TB, dir string) {
	tb.Helper()

	SkipWindows(tb, "dir permissions are not enforced this way on Windows")
	if os.Geteuid() == 0 {
		tb.Skip("dir permissions are not enforced for root")
	}

	require.NoError(tb, os.Chmod(dir, 0o500)) //nolint:gosec // G302: a dir needs the execute bit.
	tb.Cleanup(func() {
		require.NoError(tb, os.Chmod(dir, 0o700)) //nolint:gosec // G302: as above.
	})
}
