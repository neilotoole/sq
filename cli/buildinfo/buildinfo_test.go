package buildinfo_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	yaml "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/buildinfo"
)

func TestJSONSchemaFor(t *testing.T) {
	for _, revision := range []string{"rev1", "rev2", "rev3"} {
		require.NotContains(t, buildinfo.JSONSchemaFor(revision).Global, "config")
	}
	for _, revision := range []string{"rev4", "rev10", "dev"} {
		require.Equal(t, "https://sq.io/jsonschema/"+revision+"/config.schema.json",
			buildinfo.JSONSchemaFor(revision).Global["config"])
	}
}

const buildinfoPkg = "github.com/neilotoole/sq/cli/buildinfo"

// releaseBuildConfigs are the goreleaser configs that build sq binaries.
// The other goreleaser configs reuse those binaries.
var releaseBuildConfigs = []string{
	".goreleaser-darwin.yml",
	".goreleaser-linux-amd64.yml",
	".goreleaser-linux-arm64.yml",
	".goreleaser-windows.yml",
}

var ldflagX = regexp.MustCompile(`-X\s+(\S+)\.(\w+)=(\S*)`)

// goreleaserBuild is an entry in the builds list of a goreleaser config.
type goreleaserBuild struct {
	Ldflags []string `yaml:"ldflags"`
}

// TestGoreleaserLdflags verifies that every -X ldflag in the goreleaser
// configs names a variable that exists in package buildinfo. The linker
// silently ignores an -X flag for a variable that doesn't exist, so a moved
// or renamed variable would otherwise go unnoticed. The GitHub CLI shipped
// releases without update notices for that reason:
// https://github.com/cli/cli/issues/10242.
func TestGoreleaserLdflags(t *testing.T) {
	vars := packageVars(t)
	require.NotContains(t, vars, "UpdateCheck")

	configs, err := filepath.Glob(filepath.Join("..", "..", ".goreleaser*.yml"))
	require.NoError(t, err)
	require.NotEmpty(t, configs)

	for _, name := range releaseBuildConfigs {
		require.Contains(t, configs, filepath.Join("..", "..", name))
	}

	for _, config := range configs {
		t.Run(filepath.Base(config), func(t *testing.T) {
			data, err := os.ReadFile(config)
			require.NoError(t, err)

			var doc struct {
				Builds []goreleaserBuild `yaml:"builds"`
			}
			require.NoError(t, yaml.Unmarshal(data, &doc))

			isRelease := slices.Contains(releaseBuildConfigs, filepath.Base(config))
			if isRelease {
				require.NotEmpty(t, doc.Builds)
			}

			for _, build := range doc.Builds {
				got := map[string]string{}
				for _, m := range ldflagX.FindAllStringSubmatch(strings.Join(build.Ldflags, "\n"), -1) {
					require.Equal(t, buildinfoPkg, m[1], "ldflag %q", m[0])
					require.Contains(t, vars, m[2], "ldflag %q names a variable not in package buildinfo", m[0])
					got[m[2]] = m[3]
				}
				if isRelease {
					require.NotContains(t, got, "UpdateCheck")
					// Without a version, it's a development build, which never shows
					// notices about new releases.
					require.NotEmpty(t, got["Version"])
				}
			}
		})
	}
}

// packageVars returns the names of the package-level variables declared in
// package buildinfo.
func packageVars(t *testing.T) []string {
	t.Helper()

	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	var names []string
	fset := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}

		f, err := parser.ParseFile(fset, file, nil, 0)
		require.NoError(t, err)

		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, ident := range vs.Names {
					names = append(names, ident.Name)
				}
			}
		}
	}
	return names
}

func TestInfo_OlderThan(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		version   string
		wantOlder bool // Older than v0.58.2?
	}{
		{version: "", wantOlder: true},
		{version: buildinfo.DefaultVersion, wantOlder: true},
		{version: "v0.58.1", wantOlder: true},
		{version: "v0.58.2"},
		{version: "v0.59.0"},
		{version: "v0.58.1-7-gabc1234", wantOlder: true},
		{version: "v0.58.2-7-gabc1234"},
		{version: "v0.58.2-7-gabc1234-dirty"},
		{version: "v0.58.2-dirty"},
	}

	for _, tc := range testCases {
		t.Run(tc.version, func(t *testing.T) {
			t.Parallel()
			bi := buildinfo.Info{Version: tc.version}
			require.Equal(t, tc.wantOlder, bi.OlderThan("v0.58.2"))
		})
	}
}
