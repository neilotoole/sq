package main

import (
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/libsq/core/errz"
)

func diffCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "diff BEFORE [AFTER]",
		Short: "Report structural changes between two sq schema collections",
		Long: `Compare the schemas in two local Git revisions or collection directories.
AFTER defaults to the current checkout's jsonschema/ directory, including edits.
Use git:REF to disambiguate a Git revision from an existing directory.
Use --generated instead of AFTER to compare with fresh schemas built in memory
from this checkout. Rebuild jsonschemer after changing Go types.

Write aligned text to stdout by default. Use --markdown for tables with links
to the catalogs and schemas. Save the report in the current directory so
relative links to the working tree resolve.
Differences exit successfully. Invalid inputs fail.
No files are written, checked out or downloaded.`,
		Example: `  jsonschemer diff v0.57.0
  jsonschemer diff v0.57.0 HEAD --command inspect
  jsonschemer diff HEAD --generated
  jsonschemer diff v0.57.0 HEAD --command inspect --markdown > inspect.md
  jsonschemer diff ./before ./after --command "driver ls"`,
		Args: cobra.RangeArgs(1, 2), RunE: runDiff,
	}
	cmd.Flags().String("command", "", "only this command, including all its output modes")
	cmd.Flags().Bool("generated", false, "generate the second collection in memory from this checkout")
	cmd.Flags().Bool("markdown", false, "write the report as Markdown")
	return cmd
}

type diffInput struct {
	files                 collection
	label, revision, base string
}

func readDiffInput(ctx context.Context, arg string) (diffInput, error) {
	var in diffInput
	var hash string
	var err error
	ref, forceGit := strings.CutPrefix(arg, "git:")
	root, rootErr := findRoot()
	switch {
	case !forceGit && isDirectory(arg):
		in.label = arg
		in.files, err = readCollection(arg)
		// Arbitrary collection directories also work outside an sq checkout.
		if dir, absErr := filepath.Abs(arg); absErr == nil && rootErr == nil && dir == filepath.Join(root, "jsonschema") {
			in.base = checkoutBase(root)
		}
	case rootErr != nil:
		return in, rootErr
	case arg == "":
		in.label = "working tree"
		in.files, err = readCollection(filepath.Join(root, "jsonschema"))
		in.base = checkoutBase(root)
	default:
		hash, err = commitAt(ctx, root, ref)
		if err != nil {
			return in, errz.Wrapf(err, "resolve %q", ref)
		}
		if ref == hash {
			in.label = "commit " + hash[:12]
		} else {
			in.label = ref + " (" + hash[:12] + ")"
		}
		in.files, err = readDevelopment(ctx, root, hash)
	}
	if err != nil {
		return in, err
	}
	if err = in.validate(); err != nil {
		return in, err
	}
	if hash != "" {
		in.base = gitDiffBase(hash)
	}
	return in, nil
}

func (in *diffInput) validate() error {
	rev := strings.TrimSpace(string(in.files[revisionFile]))
	if rev != "dev" && !revisionPattern.MatchString(rev) {
		return errz.Errorf("%s has no valid schema collection", in.label)
	}
	if err := checkCatalog(in.files, rev); err != nil {
		return errz.Wrap(err, in.label)
	}
	in.revision = rev
	return nil
}

// Link generated schemas to HEAD only if the committed files match exactly.
// A PR that forgot to regenerate them still gets the actual comparison.
func generatedDiffInput(ctx context.Context, warnings io.Writer) (diffInput, error) {
	var in diffInput
	root, err := findRoot()
	if err != nil {
		return in, err
	}
	hash, err := commitAt(ctx, root, "HEAD")
	if err != nil {
		return in, err
	}
	in.label = "generated at " + hash[:12]
	in.files, err = generateCheckout(filepath.Join(root, "jsonschema"), warnings, false)
	if err != nil {
		return in, err
	}
	if err = in.validate(); err != nil {
		return in, err
	}
	committed, err := readDevelopment(ctx, root, hash)
	if err != nil {
		return in, err
	}
	if in.files.equal(committed) {
		in.base = gitDiffBase(hash)
	}
	return in, nil
}

// A Markdown report written to stdout has no known destination. Resolve
// working tree links from the directory where the user ran the command.
func checkoutBase(root string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(cwd, root)
	if err != nil {
		return ""
	}
	return filepath.ToSlash(rel) + publicSchema
}

// A local tag can refer to an unpublished release. Offline comparisons link
// to the exact Git input. Release reports use the publication history.
func gitDiffBase(hash string) string {
	return "https://" + modulePath + "/blob/" + hash + publicSchema
}

func isDirectory(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.IsDir()
}

func runDiff(cmd *cobra.Command, args []string) error {
	generated, _ := cmd.Flags().GetBool("generated")
	if generated && len(args) > 1 {
		return errz.New("cannot use --generated with AFTER")
	}
	before, err := readDiffInput(cmd.Context(), args[0])
	if err != nil {
		return err
	}
	var after diffInput
	switch {
	case generated:
		after, err = generatedDiffInput(cmd.Context(), cmd.ErrOrStderr())
	case len(args) == 2:
		after, err = readDiffInput(cmd.Context(), args[1])
	default:
		after, err = readDiffInput(cmd.Context(), "")
	}
	if err != nil {
		return err
	}
	filter, _ := cmd.Flags().GetString("command")
	report, err := compareCollections(before, after, filter)
	if err != nil {
		return err
	}
	markdown, _ := cmd.Flags().GetBool("markdown")
	render := report.text
	if markdown {
		render = report.markdown
	}
	_, err = io.WriteString(cmd.OutOrStdout(), render())
	return errz.Err(err)
}

// Use stable relative paths for pairing. Catalog titles are editable examples.
func schemaName(file string) (command, mode string) {
	stem := strings.TrimSuffix(path.Base(file), ".schema.json")
	if !strings.HasPrefix(file, "cmd/") {
		return "jsonschema " + stem, ""
	}
	name, mode, _ := strings.Cut(stem, "--")
	return strings.ReplaceAll(name, "-", " "), mode
}

func compareCollections(before, after diffInput, filter string) (diffReport, error) {
	report := diffReport{before: before, after: after, filter: filter}
	for _, file := range unionKeys(before.files, after.files) {
		if !schemaPath(file) {
			continue
		}
		name, mode := schemaName(file)
		if filter != "" && name != filter {
			continue
		}
		report.total++
		changes, err := compareEntry(before, after, file)
		if err != nil {
			return diffReport{}, errz.Wrap(err, file)
		}
		if len(changes) > 0 {
			report.groups = append(report.groups, diffGroup{command: name, mode: mode, file: file, changes: changes})
		}
	}
	if report.total == 0 {
		return diffReport{}, errz.Errorf("no schemas match command %q", filter)
	}
	return report, nil
}

func compareEntry(before, after diffInput, file string) ([]fieldChange, error) {
	var pair [2]shape
	for i, input := range []diffInput{before, after} {
		if data, ok := input.files[file]; ok {
			s, err := outputShape(data)
			if err != nil {
				return nil, errz.Wrap(err, input.label)
			}
			pair[i] = s
		}
	}
	switch {
	case pair[0] == nil:
		return []fieldChange{{"$", "Schema added", "absent", describeShape(pair[1])}}, nil
	case pair[1] == nil:
		return []fieldChange{{"$", "Schema removed", describeShape(pair[0]), "absent"}}, nil
	default:
		return compareShapes("$", pair[0], pair[1]), nil
	}
}
