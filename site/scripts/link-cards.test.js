// Check that only a page with a link to a GitHub issue or PR loads the cards,
// and that the browser, the site build and Netlify agree on where the data is.
const { afterAll, beforeAll, expect, test } = require("bun:test");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { linkCardsUrl } = require("./gen-site-data.js");
const { resolveHugoBin } = require("./resolve-hugo.js");

const site = path.join(__dirname, "..");
const hugo = resolveHugoBin(site).bin;
const redirects = fs.readFileSync(path.join(site, "static/_redirects"), "utf8");
let dir;

const read = (file) => fs.readFileSync(path.join(dir, "public", file), "utf8");
const scriptOf = (page) => read(`${page}/index.html`).match(/<script src="([^"]+)"/)[1];

beforeAll(() => {
  dir = fs.mkdtempSync(path.join(os.tmpdir(), "sq-link-cards-"));
  function write(name, data) {
    const file = path.join(dir, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, data);
  }
  for (const file of ["layouts/partials/footer/link-cards.html", "assets/js/link-cards.js"]) {
    write(file, fs.readFileSync(path.join(site, file)));
  }
  const pkg = "node_modules/link-hovercard";
  fs.cpSync(path.join(site, pkg), path.join(dir, pkg), { recursive: true });
  write("hugo.toml", "");
  write("layouts/_default/single.html", '{{ .Content }}{{ partial "footer/link-cards.html" . }}');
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
  expect(scriptOf(page)).toMatch(/^\/js\/link-cards\.min\.[0-9a-f]+\.js$/);
  const js = read(scriptOf(page));
  // js.Build includes link-hovercard.
  expect(js).toContain("Closed as not planned");
  // The icons' license requires both notices.
  expect(js).toContain("Copyright (c) 2026 GitHub Inc.");
  expect(js).toContain("Permission is hereby granted, free of charge");
});

test("a page without one doesn't", () => {
  expect(read("repo/index.html")).not.toContain("<script");
});

test("the browser asks only sq.io, for files that exist there", () => {
  // The package's main module looks cards up on GitHub, but its core doesn't
  // unless asked to.
  const src = fs.readFileSync(path.join(site, "assets/js/link-cards.js"), "utf8");
  expect(src.match(/\bfrom\s*"[^"]*"|\bimport\s*["(].*/g)).toEqual(['from "link-hovercard/core"']);
  const js = read(scriptOf("issue"));
  const sources = JSON.parse(js.match(/sources:(\[[^\]]*"[^\]]*\])/)[1]);
  expect(sources).toEqual(["/link-hovercard/cards.json", "/link-hovercard-saved/cards.json"]);
  expect(redirects).toContain(`\n${path.posix.dirname(sources[0])}/* https://`);
  const saved = `static${sources[1]}`;
  const ignored = `\n${path.posix.dirname(saved)}/\n`;
  expect(fs.readFileSync(path.join(site, ".gitignore"), "utf8")).toContain(ignored);

  // Run the site build's generator on a copy, with a fetch that has only the cards.
  const copy = path.join(dir, "site");
  for (const file of [
    "data/github.toml",
    "scripts/gen-site-data.js",
    "scripts/version-fetch.js",
    "static/_redirects",
  ]) {
    fs.cpSync(path.join(site, file), path.join(copy, file));
  }
  const data = { version: 1, cards: { "a/b#1": { type: "issue", state: "open", title: "A" } } };
  const preload = path.join(copy, "fetch.js");
  fs.writeFileSync(
    preload,
    `globalThis.fetch = async (url) =>
      String(url) === ${JSON.stringify(linkCardsUrl(redirects))}
        ? Response.json(${JSON.stringify(data)})
        : Response.error();`,
  );
  const args = ["--preload", preload, path.join(copy, "scripts/gen-site-data.js")];
  const env = { ...process.env, SQ_SITE_OFFLINE: "0" };
  const run = spawnSync(process.execPath, args, { env, encoding: "utf8" });
  expect(run.stderr).not.toContain("GitHub link cards");
  expect(JSON.parse(fs.readFileSync(path.join(copy, saved), "utf8"))).toEqual(data);
});

test("linkCardsUrl reads the rule in static/_redirects", () => {
  expect(linkCardsUrl(redirects)).toMatch(/\/site-link-hovercard\/cards\.json$/);
  expect(() => linkCardsUrl("/version /version.json 200!")).toThrow("no /link-hovercard/* rule");
});

test("the script isn't older than the Action that writes its data", () => {
  // A script ignores data in a newer format than its own. Dependabot updates the
  // two in separate PRs, so merge the npm package's first.
  const workflow = fs.readFileSync(
    path.join(site, "../.github/workflows/site-link-cards.yml"),
    "utf8",
  );
  const [, action] = workflow.match(/uses: neilotoole\/link-hovercard@[0-9a-f]{40} # v(\S+)/);
  const { version } = JSON.parse(
    fs.readFileSync(path.join(site, "node_modules/link-hovercard/package.json"), "utf8"),
  );
  expect(Bun.semver.order(version, action)).toBeGreaterThanOrEqual(0);
});
