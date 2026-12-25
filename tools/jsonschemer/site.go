package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const (
	schemaRoot   = "/jsonschema"
	publicSchema = schemaRoot + "/"
	production   = "https://sq.io"
)

// A sitePlan contains only published records and resources. Aliases are
// HTTP 200 rewrites so they never change the canonical identifiers.
type sitePlan struct {
	manifest
	trees   map[string]collection
	aliases map[string]string
	latest  string
}

func siteCommand() *cobra.Command {
	site := &cobra.Command{Use: "site", Short: "Assemble and check the schema section of sq.io"}
	site.PersistentFlags().String("root", "", "sq checkout (default current checkout)")
	site.PersistentFlags().String("dev-ref", "HEAD", "pinned commit supplying the development collection")
	site.PersistentFlags().String("release", "", "require this stable release and its checkout")
	build := &cobra.Command{
		Use: "build", Short: "Assemble schemas in an existing Hugo build",
		Args: cobra.NoArgs, RunE: runSite,
	}
	build.Flags().String("output", "", "Hugo output (default site/public)")
	verify := &cobra.Command{
		Use: "verify", Short: "Check served JSON Schemas and aliases",
		Args: cobra.NoArgs, RunE: runSite,
	}
	verify.Flags().String("url", production, "site origin")
	verify.Flags().Bool("nightly", false, "report development snapshot drift without failing")
	site.AddCommand(build, verify)
	return site
}

func runSite(cmd *cobra.Command, _ []string) error {
	root, err := cmd.Flags().GetString("root")
	if err != nil {
		return errz.Err(err)
	}
	if root == "" {
		root, err = findRoot()
	} else {
		err = checkRoot(root)
	}
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	h, err := discover(ctx, root)
	if err != nil {
		return err
	}
	release, _ := cmd.Flags().GetString("release")
	devRef, _ := cmd.Flags().GetString("dev-ref")
	current, err := readManifest(root)
	if err != nil {
		return err
	}
	plan, err := h.publishedSite(current, release)
	if err != nil {
		return err
	}
	if release != "" {
		head, headErr := commitAt(ctx, root, "HEAD")
		if headErr != nil {
			return headErr
		}
		pinned, tagErr := commitAt(ctx, root, "refs/tags/"+release)
		if tagErr != nil {
			return tagErr
		}
		if head != pinned {
			return errz.Errorf("checkout does not match %s", release)
		}
	}
	dev, err := readDevelopment(ctx, root, devRef)
	if err != nil {
		return err
	}
	nightly := cmd.Name() == "verify" && cmd.Flags().Changed("nightly")
	if nightly {
		nightly, _ = cmd.Flags().GetBool("nightly")
	}
	if err = plan.withDevelopment(dev); err != nil {
		rev := strings.TrimSpace(string(dev[revisionFile]))
		if !nightly || !revisionPattern.MatchString(rev) || plan.trees[rev] != nil {
			return err
		}
		// Nightly checks cannot publish. A prepared commit may wait for its tag.
		fmt.Fprintf(cmd.ErrOrStderr(), "development snapshot pending: %v\n", err)
	}
	if cmd.Name() == "build" {
		dir, _ := cmd.Flags().GetString("output")
		if dir == "" {
			dir = filepath.Join(root, "site", "public")
		}
		if err = plan.build(dir); err != nil {
			return err
		}
		// Verify live history last, immediately before the caller uploads.
		if err = plan.preserve(ctx, newSiteReader(production, cmd.ErrOrStderr())); err != nil {
			return err
		}
	} else {
		base, _ := cmd.Flags().GetString("url")
		if err = plan.verify(ctx, newSiteReader(strings.TrimSuffix(base, "/"), cmd.ErrOrStderr()), nightly); err != nil {
			return err
		}
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Verified %d published revisions through %s\n", len(plan.Revisions), plan.latest)
	return nil
}

func commitAt(ctx context.Context, root, ref string) (string, error) {
	data, err := commandOutput(ctx, root, "git", "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	return strings.TrimSpace(string(data)), err
}

// Read the committed files without checking out master or importing newer types.
// A missing directory is the bootstrap case. A failed lookup is never absence.
func readDevelopment(ctx context.Context, root, ref string) (collection, error) {
	hash, err := commitAt(ctx, root, ref)
	if err != nil {
		return nil, err
	}
	names, err := commandOutput(ctx, root, "git", "ls-tree", "-rz", "--name-only", hash, "--", "jsonschema/")
	if err != nil || len(names) == 0 {
		return nil, err
	}
	files := collection{}
	for _, file := range strings.Split(string(names), "\x00") {
		name := strings.TrimPrefix(file, "jsonschema/")
		if name != catalogFile && name != revisionFile && !schemaPath(name) {
			continue
		}
		b, readErr := commandOutput(ctx, root, "git", "show", hash+":"+file)
		if readErr != nil {
			return nil, readErr
		}
		files[name] = b
	}
	return files, nil
}

func (h history) publishedSite(current manifest, release string) (*sitePlan, error) {
	p := &sitePlan{
		manifest: manifest{Revisions: map[string]record{}},
		trees:    map[string]collection{}, aliases: map[string]string{},
	}
	for _, v := range h.versions() {
		t := h[v]
		if !t.published {
			continue
		}
		rev := t.revision
		rec := t.inventory.Revisions[rev]
		if current.Revisions[rev] != rec {
			return nil, errz.Errorf("website manifest missing or changed %s", rev)
		}
		if _, ok := p.trees[rev]; !ok {
			files := h[rec.Introduced].files
			if err := checkCatalog(files, rev); err != nil {
				return nil, err
			}
			p.trees[rev] = files
			p.Revisions[rev] = rec
		}
		p.latest = v
		p.aliases[v] = rev
	}
	if p.latest == "" {
		return nil, errz.New("no published schema collection")
	}
	if release != "" && release != p.latest {
		return nil, errz.Errorf("release %s is not the latest stable release %s", release, p.latest)
	}
	for rev, rec := range current.Revisions {
		if h[rec.Introduced].published && p.Revisions[rev] != rec {
			return nil, errz.Errorf("unexpected published record %s", rev)
		}
	}
	p.aliases["latest"] = p.aliases[p.latest]
	return p, nil
}

var validSchemaPath = regexp.MustCompile(`^[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*([.][a-zA-Z0-9_-]+)*[.]schema[.]json$`)

func siteCatalog(data []byte, rev string) ([]string, error) {
	var cat catalog
	if err := json.Unmarshal(data, &cat); err != nil {
		return nil, errz.Wrap(err, "read schema catalog")
	}
	if cat.Version != 1 || len(cat.Schemas) == 0 {
		return nil, errz.Errorf("invalid catalog for %s", rev)
	}
	prefix := production + publicSchema + rev + "/"
	names := make([]string, 0, len(cat.Schemas))
	seen := map[string]bool{}
	for _, e := range cat.Schemas {
		name, ok := strings.CutPrefix(e.URL, prefix)
		if !ok || !schemaPath(name) || !validSchemaPath.MatchString(name) || seen[name] {
			return nil, errz.Errorf("invalid or duplicate %s catalog entry %q", rev, e.URL)
		}
		seen[name] = true
		names = append(names, name)
	}
	return names, nil
}

func checkCatalog(files collection, rev string) error {
	names, err := siteCatalog(files[catalogFile], rev)
	if err != nil {
		return err
	}
	if len(files) != len(names)+2 || string(files[revisionFile]) != rev+"\n" {
		return errz.Errorf("inconsistent collection %s", rev)
	}
	for _, name := range names {
		var doc struct {
			ID string `json:"$id"`
		}
		if json.Unmarshal(files[name], &doc) != nil || doc.ID != production+publicSchema+rev+"/"+name {
			return errz.Errorf("missing schema or wrong identifier for %s/%s", rev, name)
		}
	}
	return nil
}

// Only two fields depend on revision. Literal examples can contain URLs too.
func sameContent(dev, stable collection) bool {
	if len(dev) != len(stable) {
		return false
	}
	rev := strings.TrimSpace(string(stable[revisionFile]))
	for name, data := range dev {
		if name == revisionFile {
			continue
		}
		if name == catalogFile {
			var cat catalog
			if json.Unmarshal(data, &cat) != nil {
				return false
			}
			for i := range cat.Schemas {
				cat.Schemas[i].URL = strings.Replace(cat.Schemas[i].URL, "/jsonschema/dev/", "/jsonschema/"+rev+"/", 1)
			}
			var err error
			data, err = encode(cat)
			if err != nil {
				return false
			}
		} else {
			prefix := `"$id": "https://sq.io/jsonschema/`
			data = bytes.Replace(data, []byte(prefix+"dev/"), []byte(prefix+rev+"/"), 1)
		}
		if !bytes.Equal(data, stable[name]) {
			return false
		}
	}
	return true
}

func (p *sitePlan) withDevelopment(dev collection) error {
	if dev == nil {
		return nil
	}
	rev := strings.TrimSpace(string(dev[revisionFile]))
	if rev != "dev" {
		stable, ok := p.trees[rev]
		if !ok {
			return errz.Errorf("development revision %q is unpublished", rev)
		}
		if !stable.equal(dev) {
			return errz.Errorf("master changed frozen %s", rev)
		}
		p.aliases["dev"] = rev
		return nil
	}
	if err := checkCatalog(dev, rev); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(p.trees)) {
		if sameContent(dev, p.trees[key]) {
			p.aliases["dev"] = key
			return nil
		}
	}
	p.trees["dev"] = dev
	return nil
}
