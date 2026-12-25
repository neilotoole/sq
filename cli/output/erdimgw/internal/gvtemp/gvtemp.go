// Package gvtemp makes go-graphviz keep its cache in the user's own temp dir.
//
// When a program that imports go-graphviz starts, the library's init func
// compiles Graphviz, and caches the compiled code in "go-graphviz" in the
// system temp dir. On Linux, that's usually /tmp/go-graphviz for every user.
// The cache belongs to the first user to run sq, and go-graphviz panics if it
// can't read it, so sq would crash at startup for everyone else, whatever the
// command. Nor should sq load compiled code from a dir that another user may
// have created.
//
// go-graphviz has no option for the location of its cache, but it uses the
// TMPDIR envar. So this package's init func points TMPDIR at the dir from
// [usertemp.Make], go-graphviz's init func runs, and then erdimgw's init func
// calls [Restore]. It doesn't stop go-graphviz from doing that work at startup:
// see https://github.com/neilotoole/sq/issues/1194.
//
// # Init order
//
// This package's init func must run before that of go-graphviz's internal/wasm
// package. Go sorts all of a program's packages by import path, and repeatedly
// initializes the first one whose imports are already initialized. internal/wasm
// imports github.com/tetratelabs/wazero, which sorts after this package. As long
// as wazero also depends on every package that this one (and usertemp) depends
// on, this package is ready no later than wazero is, and goes first. So this
// package and usertemp must import only standard library packages that wazero
// also depends on. TestGraphvizTempDir, in erdimgw, verifies the result.
package gvtemp

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/neilotoole/sq/libsq/core/ioz/usertemp"
)

const envTmpDir = "TMPDIR"

var (
	origTmpDir    string
	origTmpDirSet bool
)

func init() { //nolint:gochecknoinits // It must run before go-graphviz's init func.
	if runtime.GOOS == "windows" {
		// The system temp dir is already the user's own.
		return
	}

	origTmpDir, origTmpDirSet = os.LookupEnv(envTmpDir)
	dir, err := usertemp.Make()
	if err != nil {
		// go-graphviz works without a cache, but more slowly, if it can't create
		// the cache dir. It can't create one in this dir, which can't exist.
		dir = filepath.Join(os.DevNull, "sq")
	}
	_ = os.Setenv(envTmpDir, dir)
}

// Restore restores the TMPDIR envar to the value it had when the program
// started. Call it from the init func of the package that imports go-graphviz,
// which runs after go-graphviz's own init func.
func Restore() {
	switch {
	case runtime.GOOS == "windows":
	case origTmpDirSet:
		_ = os.Setenv(envTmpDir, origTmpDir)
	default:
		_ = os.Unsetenv(envTmpDir)
	}
}
