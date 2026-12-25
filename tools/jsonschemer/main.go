// Command jsonschemer generates and verifies the JSON contracts for sq.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"golang.org/x/mod/modfile"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const modulePath = "github.com/neilotoole/sq"

func main() {
	// Importing cli disables command sorting for sq. Keep this tool alphabetical.
	cobra.EnableCommandSorting = true
	if err := command().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func command() *cobra.Command {
	root := &cobra.Command{Use: "jsonschemer", Short: "Maintain sq JSON Schemas", SilenceUsage: true, SilenceErrors: true}
	root.CompletionOptions.DisableDefaultCmd = true
	generate := &cobra.Command{
		Use: "generate", Short: "Regenerate the checkout's schemas and catalog",
		Args: cobra.NoArgs, RunE: runGenerate,
	}
	generate.Flags().String("output", "", "destination directory (default jsonschema/)")
	root.AddCommand(releaseCommand(), siteCommand(), diffCommand(), generate,
		&cobra.Command{Use: "check", Short: "Check freshness and determinism", Args: cobra.NoArgs, RunE: runGenerate},
		&cobra.Command{
			Use: "validate SCHEMA [INPUT]", Short: "Validate one local JSON document",
			Args: cobra.RangeArgs(1, 2), RunE: runValidate,
		})
	return root
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", errz.Err(err)
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && modfile.ModulePath(data) == modulePath {
			return dir, nil
		}
		if err != nil && !os.IsNotExist(err) {
			return "", errz.Err(err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errz.New("cannot find sq module root")
		}
		dir = parent
	}
}

func runGenerate(cmd *cobra.Command, _ []string) error {
	root, err := findRoot()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "jsonschema")
	check := cmd.Name() == "check"
	files, err := generateCheckout(dir, cmd.ErrOrStderr(), check)
	if err != nil || check {
		return err
	}
	out, err := cmd.Flags().GetString("output")
	if err != nil {
		return errz.Err(err)
	}
	if out != "" {
		dir = out
	}
	return files.write(dir)
}

// generateCheckout keeps a numbered revision only when its bytes still match.
// A freshness check also requires a second, identical generation.
func generateCheckout(dir string, warnings io.Writer, check bool) (collection, error) {
	rev, err := readRevision(dir)
	if err != nil {
		return nil, err
	}
	files, err := generate(rev, warnings)
	if err != nil {
		return nil, err
	}
	current, err := readCollection(dir)
	if err != nil {
		return nil, err
	}
	if check {
		var repeat collection
		repeat, err = generate(rev, io.Discard)
		if err != nil {
			return nil, err
		}
		if !files.equal(repeat) {
			return nil, errz.New("non-deterministic schema generation")
		}
		if !files.equal(current) {
			return nil, errz.New("stale schema collection: run make jsonschema")
		}
		return files, nil
	}
	if rev != "dev" && !files.equal(current) {
		files, err = generate("dev", io.Discard)
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func runValidate(cmd *cobra.Command, args []string) error {
	data, err := os.ReadFile(args[0])
	if err != nil {
		return errz.Err(err)
	}
	in := cmd.InOrStdin()
	if len(args) == 2 && args[1] != "-" {
		f, err := os.Open(args[1])
		if err != nil {
			return errz.Err(err)
		}
		defer f.Close()
		in = f
	}
	return validate(bytes.NewReader(data), in)
}
