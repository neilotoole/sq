// Check that only a page with a link to a GitHub issue or PR loads the cards,
// and that the site build can find the data that Netlify serves.
const { afterAll, beforeAll, expect, test } = require("bun:test");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { ghCardsUrl } = require("./gen-site-data.js");
const { resolveHugoBin } = require("./resolve-hugo.js");

const site = path.join(__dirname, "..");
const hugo = resolveHugoBin(site).bin;
let dir;

const read = (file) => fs.readFileSync(path.join(dir, "public", file), "utf8");

beforeAll(() => {
  dir = fs.mkdtempSync(path.join(os.tmpdir(), "sq-gh-cards-partial-"));
  function write(name, data) {
    const file = path.join(dir, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, data);
  }
  for (const file of [
    "layouts/partials/footer/gh-cards.html",
    "assets/js/gh-cards.js",
    "assets/js/gh-cards-lib.js",
  ]) {
    write(file, fs.readFileSync(path.join(site, file)));
  }
  write("hugo.toml", "");
  write("layouts/_default/single.html", '{{ .Content }}{{ partial "footer/gh-cards.html" . }}');
  write("content/issue.md", "[#1](https://github.com/neilotoole/sq/issues/1)");
  write("content/pr.md", "[#2](https://github.com/neilotoole/sq/pull/2/files)");
  write("content/repo.md", "[sq](https://github.com/neilotoole/sq/issues)");

  const run = spawnSync(hugo, [], { cwd: dir, encoding: "utf8" });
  if (run.status !== 0) {
    throw new Error(run.stdout + run.stderr);
  }
});

afterAll(() => fs.rmSync(dir, { recursive: true, force: true }));

test.each(["issue", "pr"])("a page with a link to an %s loads the cards", (page) => {
  const src = read(`${page}/index.html`).match(/<script src="([^"]+)"/)[1];
  expect(src).toMatch(/^\/js\/gh-cards\.min\.[0-9a-f]+\.js$/);
  // js.Build includes gh-cards-lib.js.
  expect(read(src)).toContain("Closed as not planned");
  // The icons' license requires both notices.
  expect(read(src)).toContain("Copyright (c) 2026 GitHub Inc.");
  expect(read(src)).toContain("Permission is hereby granted, free of charge");
});

test("a page without one doesn't", () => {
  expect(read("repo/index.html")).not.toContain("<script");
});

test("ghCardsUrl reads the rule in static/_redirects", () => {
  const redirects = fs.readFileSync(path.join(site, "static/_redirects"), "utf8");
  expect(ghCardsUrl(redirects)).toMatch(/\/site-gh-cards\/gh-cards\.json$/);
  expect(() => ghCardsUrl("/version /version.json 200!")).toThrow("no /gh-cards.json rule");
});
