package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/mod/modfile"

	"github.com/neilotoole/sq/libsq/core/errz"
)

func releaseCommand() *cobra.Command {
	release := &cobra.Command{Use: "release", Short: "Prepare and verify a release"}
	prepare := &cobra.Command{
		Use: "prepare VERSION", Short: "Prepare the collection, archive and comparison reports",
		Args: cobra.ExactArgs(1), RunE: runRelease,
	}
	prepare.Flags().String("supersede", "", "permanently failed tag to supersede")
	archive := &cobra.Command{
		Use: "archive", Short: "Reproduce the prepared archive",
		Args: cobra.NoArgs, RunE: runArchive,
	}
	archive.Flags().String("output", "", "archive destination")
	archive.Flags().String("root", "", "sq checkout to archive")
	verify := &cobra.Command{
		Use: "verify VERSION", Short: "Verify the checkout",
		Args: cobra.ExactArgs(1), RunE: runRelease,
	}
	verify.Flags().Bool("markdown", false, "print the verified release comparison as Markdown")
	release.AddCommand(prepare, archive, verify)
	return release
}

func readManifest(root string) (manifest, error) {
	data, err := os.ReadFile(filepath.Join(root, "jsonschema", manifestFile))
	if err != nil {
		return manifest{}, errz.Err(err)
	}
	return decodeManifest(data)
}

func runRelease(cmd *cobra.Command, args []string) error {
	root, err := findRoot()
	if err != nil {
		return err
	}
	version := args[0]
	if !versionOK(version) {
		return errz.Errorf("invalid application version %q", version)
	}
	current, err := readManifest(root)
	if err != nil {
		return err
	}
	h, err := discover(cmd.Context(), root)
	if err != nil {
		return err
	}
	supersede := ""
	if cmd.Name() == "prepare" {
		supersede, err = cmd.Flags().GetString("supersede")
		if err != nil {
			return errz.Err(err)
		}
	}
	plan, err := h.plan(root, version, supersede, current)
	if err != nil {
		return err
	}
	return h.finishRelease(cmd, root, version, plan)
}

func (h history) finishRelease(cmd *cobra.Command, root, version string, plan candidate) error {
	_, frozen := h[version]
	prepare := cmd.Name() == "prepare" && !frozen
	markdown, _ := cmd.Flags().GetBool("markdown")
	dir := filepath.Join(root, "jsonschema")
	if !prepare {
		if err := plan.apply(dir, true); err != nil {
			return err
		}
	}
	// Check the same comparison locally and on tags, regardless of output format.
	// During preparation, finish the comparison before changing the checkout.
	reports, err := h.reports(version, plan.files)
	if err != nil {
		return err
	}
	if prepare {
		if err = plan.apply(dir, false); err != nil {
			return err
		}
		if err = writeArchive(root, "", plan.archive); err != nil {
			return err
		}
		if err = reports.write(root); err != nil {
			return err
		}
	}
	switch {
	case markdown:
		_, err = fmt.Fprint(cmd.OutOrStdout(), reports.markdown)
	case prepare:
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s%s", version, plan.files[revisionFile], reports.text)
	default:
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s", version, plan.files[revisionFile])
	}
	return errz.Err(err)
}

func runArchive(cmd *cobra.Command, _ []string) error {
	root, err := cmd.Flags().GetString("root")
	if err != nil {
		return errz.Err(err)
	}
	if root == "" {
		root, err = findRoot()
		if err != nil {
			return err
		}
	} else if err = checkRoot(root); err != nil {
		return err
	}
	dest, err := cmd.Flags().GetString("output")
	if err != nil {
		return errz.Err(err)
	}
	dir := filepath.Join(root, "jsonschema")
	rev, err := readRevision(dir)
	if err != nil {
		return err
	}
	m, err := readManifest(root)
	if err != nil {
		return err
	}
	rec, ok := m.Revisions[rev]
	if !ok {
		return errz.Errorf("no archive record for %s", rev)
	}
	files, err := readCollection(dir)
	if err != nil {
		return err
	}
	inputs, err := fromDisk(root, files)
	if err != nil {
		return err
	}
	// Prefer the originating tag even if the local manifest and archive agree.
	// An untagged candidate or a source tarball can use its own verified bytes.
	var hash string
	if _, statErr := os.Stat(filepath.Join(root, ".git")); statErr == nil {
		out, lookupErr := commandOutput(cmd.Context(), root, "git", "tag", "--list", "--format=%(objectname)", rec.Introduced)
		if lookupErr != nil {
			return lookupErr
		}
		hash = strings.TrimSpace(string(out))
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return errz.Err(statErr)
	}
	if hash != "" {
		origin, readErr := readTag(cmd.Context(), root, rec.Introduced, hash)
		if readErr != nil {
			return readErr
		}
		if origin.revision != rev || !origin.files.equal(files) || origin.inventory.Revisions[rev] != rec {
			return errz.New("collection or archive record differs from the originating tag")
		}
		inputs = origin.snapshot
	}
	data, err := inputs.archive()
	if err != nil {
		return err
	}
	if describe(rec.Introduced, data) != rec.Archive {
		return errz.New("archive digest mismatch")
	}
	return writeArchive(root, dest, data)
}

func checkRoot(root string) error {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return errz.Err(err)
	}
	if modfile.ModulePath(data) != modulePath {
		return errz.Errorf("invalid sq root %s", root)
	}
	return nil
}

func writeArchive(root, dest string, data []byte) error {
	if dest == "" {
		dest = filepath.Join(root, "dist-jsonschema", archiveName)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return errz.Err(err)
	}
	return errz.Err(os.WriteFile(dest, data, 0o644)) //nolint:gosec // Release artifact.
}
