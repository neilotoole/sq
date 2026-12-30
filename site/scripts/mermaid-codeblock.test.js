// Render the real hook for mermaid code blocks and the partial that loads
// Mermaid, and check that only a page with a diagram loads it.
const { afterAll, beforeAll, expect, test } = require("bun:test");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { resolveHugoBin } = require("./resolve-hugo.js");

const site = path.join(__dirname, "..");
const hugo = resolveHugoBin(site).bin;
const hook = "layouts/_default/_markup/render-codeblock-mermaid.html";
const partial = "layouts/partials/footer/mermaid.html";
const script = "assets/js/mermaid.js";
const dist = "assets/js/vendor/mermaid/dist";
const chunk = "chunks/mermaid.esm.min/chunk-ABC.mjs";

const diagram = 'flowchart LR\n  a["x < y & z"] --> b';
let dir;

function read(file) {
  return fs.readFileSync(path.join(dir, "public", file), "utf8");
}

beforeAll(() => {
  dir = fs.mkdtempSync(path.join(os.tmpdir(), "sq-mermaid-codeblock-"));
  function write(name, data) {
    const file = path.join(dir, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, data);
  }

  for (const file of [hook, partial, script]) {
    write(file, fs.readFileSync(path.join(site, file)));
  }
  write("hugo.toml", "");
  write("layouts/_default/single.html", '{{ .Content }}{{ partial "footer/mermaid.html" . }}');
  write(`${dist}/mermaid.esm.min.mjs`, `import "./${chunk}";`);
  write(`${dist}/${chunk}`, "export {};");
  write("content/diagram.md", `\`\`\`mermaid\n${diagram}\n\`\`\``);
  write("content/source.md", `\`\`\`\`markdown\n\`\`\`mermaid\n${diagram}\n\`\`\`\n\`\`\`\``);

  const run = spawnSync(hugo, [], { cwd: dir, encoding: "utf8" });
  if (run.status !== 0) {
    throw new Error(run.stdout + run.stderr);
  }
});

afterAll(() => fs.rmSync(dir, { recursive: true, force: true }));

test("a mermaid block holds the escaped diagram source", () => {
  expect(read("diagram/index.html")).toContain(
    '<pre class="mermaid">flowchart LR\n  a[&#34;x &lt; y &amp; z&#34;] --&gt; b</pre>',
  );
});

test("a page with a diagram loads Mermaid from a fingerprinted URL", () => {
  const lib = read("diagram/index.html").match(/ data-lib="([^"]+)"/)[1];
  expect(lib).toMatch(/^\/js\/vendor\/mermaid\/dist\/mermaid\.esm\.min\.[0-9a-f]{64}\.mjs$/);
  // The library imports its chunks by relative URL.
  expect(read(lib)).toContain(`./${chunk}`);
  expect(read(path.join(path.dirname(lib), chunk))).toBe("export {};");
});

test("a page that only quotes a mermaid block doesn't load Mermaid", () => {
  const html = read("source/index.html");
  expect(html).not.toContain('class="mermaid"');
  expect(html).not.toContain("<script");
});
