// Render the real link hook at a non-production origin. The offline link checker
// remaps sq.io links to disk, so it cannot detect a link leaving the preview.
const { expect, test } = require("bun:test");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { resolveHugoBin } = require("./resolve-hugo.js");

const site = path.join(__dirname, "..");
const hugo = resolveHugoBin(site).bin;

function render(current, revisions) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "sq-changelog-"));
  function write(name, data) {
    const file = path.join(dir, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, data);
  }

  try {
    write("hugo.toml", 'baseURL = "https://preview.invalid/"');
    write("assets/jsonschema/REVISION", current + "\n");
    write("assets/jsonschema/revisions.json", JSON.stringify({ revisions }));
    for (const file of [
      "layouts/_default/_markup/render-link.html",
      "layouts/shortcodes/readfile.html",
    ]) {
      write(file, fs.readFileSync(path.join(site, file)));
    }
    write("layouts/_default/single.html", "{{ .Content }}");
    write(
      "content/changes/index.md",
      [
        "---",
        "preview_revision: rev2",
        "---",
        "[Before](https://sq.io/jsonschema/rev1/schemacatalog.json)",
        "[Current schemas (rev2)](https://sq.io/jsonschema/rev2/schemacatalog.json)",
        "",
        '{{< readfile file="diff.md" required="true" >}}',
      ].join("\n"),
    );
    write(
      "content/changes/diff.md",
      "[After](https://sq.io/jsonschema/rev2/cmd/inspect/inspect--table.schema.json)",
    );
    execFileSync(hugo, ["--quiet"], { cwd: dir });
    return fs.readFileSync(path.join(dir, "public/changes/index.html"), "utf8");
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

test.each([
  "dev",
  "rev2",
])("the staged %s schema and catalog follow the preview origin", (current) => {
  const html = render(current, current === "dev" ? { rev1: {} } : { rev1: {}, rev2: {} });
  const base = "https://preview.invalid/jsonschema/" + current;
  expect(html).toContain(base + "/schemacatalog.json");
  expect(html).toContain("Current schemas (" + current + ")");
  expect(html).toContain(base + "/cmd/inspect/inspect--table.schema.json");
  expect(html).toContain("https://sq.io/jsonschema/rev1/schemacatalog.json");
});

test("a later development checkout preserves published links", () => {
  const html = render("dev", { rev1: {}, rev2: {} });
  expect(html).toContain("https://sq.io/jsonschema/rev2/schemacatalog.json");
  expect(html).toContain("https://sq.io/jsonschema/rev2/cmd/inspect/inspect--table.schema.json");
  expect(html).not.toContain("/jsonschema/dev/");
});
