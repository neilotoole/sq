// Render the real hook for shell code blocks, and check how it splits a command
// from its output.
const { expect, test } = require("bun:test");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { resolveHugoBin } = require("./resolve-hugo.js");

const site = path.join(__dirname, "..");
const hugo = resolveHugoBin(site).bin;
const hook = "layouts/_default/_markup/render-codeblock-shell.html";

function render(info, code) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "sq-shell-codeblock-"));
  function write(name, data) {
    const file = path.join(dir, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, data);
  }

  try {
    write("hugo.toml", "[markup.highlight]\nnoClasses = false");
    write(hook, fs.readFileSync(path.join(site, hook)));
    write("layouts/_default/single.html", "{{ .Content }}");
    write("content/page.md", ["```" + info, code, "```"].join("\n"));
    const run = spawnSync(hugo, [], { cwd: dir, encoding: "utf8" });
    const file = path.join(dir, "public/page/index.html");
    const html = run.status === 0 ? fs.readFileSync(file, "utf8") : "";
    return { html, status: run.status, log: run.stdout + run.stderr };
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

const entities = { "&lt;": "<", "&gt;": ">", "&#34;": '"', "&#39;": "'", "&amp;": "&" };

function decode(s) {
  return s.replace(/&(lt|gt|amp|#34|#39);/g, (entity) => entities[entity]);
}

function text(html) {
  let out = "";
  const onText = (chunk) => {
    out += chunk.text;
  };
  new HTMLRewriter().onDocument({ text: onText }).transform(html);
  return decode(out).trimEnd();
}

// What the copy button copies.
function copied(html) {
  return decode(html.match(/ data-copy="([^"]*)"/)[1]);
}

// The text of each output part. An output part is the only span with a
// language-* class, and the next part starts with a new line span.
function outputs(html) {
  return html
    .split(/(?=<span class="language-)/)
    .slice(1)
    .map((part) => text(part.split(/(?=<span class="line"><span class="cl">[^\n]*class="gp")/)[0]));
}

test("output is colored in the labeled language", () => {
  const code = '$ sq inspect @sakila/pg --yaml\nhandle: "@sakila/pg"\nsize: 42';
  const { html } = render("shell {output=yaml}", code);
  expect(text(html)).toBe(code);
  expect(html).toContain('<span class="gp">$</span> sq inspect');
  expect(html).toContain('<span class="language-yaml">');
  expect(html).toContain('<span class="nt">handle</span>');
  expect(outputs(html)).toEqual(['handle: "@sakila/pg"\nsize: 42']);
});

test("the markup has what the copy button and color rules look for", () => {
  const { html } = render("shell", "$ sq version\nsq v1");
  expect(html).toMatch(
    /<div class="highlight"><pre [^>]*class="chroma"><code class="language-shell" [^>]*><span class="transcript">/,
  );
});

test.each([
  [
    "json",
    '{"size": 42}',
    ['<span class="nt">&#34;size&#34;</span>', '<span class="mi">42</span>'],
  ],
  ["diff", "-1  a\n+1  b", ['<span class="gd">-1  a', '<span class="gi">+1  b']],
  ["yml", "size: 42", ['<span class="nt">size</span>', '<span class="language-yaml">']],
  ["YAML", "size: 42", ['<span class="nt">size</span>', '<span class="language-yaml">']],
])("output=%s colors the output", (lang, output, want) => {
  const { html } = render(`shell {output=${lang}}`, "$ sq version\n" + output);
  expect(outputs(html)).toEqual([output]);
  for (const token of want) {
    expect(html).toContain(token);
  }
});

test("output without a label is plain text", () => {
  const { html } = render("shell", "$ sq .actor\nactor_id  name\n1         'PENELOPE'");
  expect(outputs(html)).toEqual(["actor_id  name\n1         'PENELOPE'"]);
  expect(html.split('<span class="language-text">')[1]).not.toMatch(/class="(m|s1)"/);
});

test.each([
  ["a backslash", "$ sq sql --src @sakila/pg \\\n  'SELECT 1'"],
  ["an open single quote", "$ sq '.actor\n  | .first_name\n  | .[0:3]'"],
  ["an open double quote", '$ sq sql "SELECT \\"name\\"\n  FROM actor"'],
  ["a quote inside a comment", "$ sq '.actor # it is\n  | .[0:3]'  # don't stop here"],
  ["a backslash in double quotes", '$ sq sql "SELECT 1 \\\n  FROM actor"'],
  ["a pipe", "$ sq .actor --json |\n  jq ."],
  ["a pipe and a comment", "$ sq .actor --json | # don't stop\n  jq ."],
  ["&&", "$ sq ping &&\n  sq ls"],
  ["a heredoc", "$ cat <<'EOF' > a.txt\nit's # text\nEOF"],
  ["a line with a $ in quotes", "$ echo 'a\n$ b'"],
])("a command continues after %s", (_, cmd) => {
  const { html } = render("shell", cmd + "\nresult");
  expect(text(html)).toBe(cmd + "\nresult");
  expect(outputs(html)).toEqual(["result"]);
});

test.each([
  ["an escaped backslash", "$ echo a\\\\"],
  ["a backslash in a comment", "$ echo a # b \\"],
  ["a quote in a comment after a semicolon", "$ echo a;# don't"],
  ["a here-string", "$ cat <<< $PASSWORD"],
])("a command doesn't continue after %s", (_, cmd) => {
  const { html, log } = render("shell", cmd + "\nresult");
  expect(outputs(html)).toEqual(["result"]);
  expect(log).not.toContain("isn't finished");
});

test("an indented prompt starts a command", () => {
  const { html } = render("shell", "  $ one\n  1");
  expect(copied(html)).toBe("one");
  expect(outputs(html)).toEqual(["  1"]);
});

test("comments and blank lines at the end are kept", () => {
  const code = "$ one\na: 1\n\n# ...";
  const { html } = render("shell {output=yaml}", code);
  expect(text(html)).toBe(code);
  expect(outputs(html)).toEqual(["a: 1\n\n# ..."]);
});

test("a comment belongs to the command below it, or else to the output", () => {
  const code = "# First\n$ one\na: 1\n# Not a command\nb: 2\n\n# Second\n$ two\nc: 3";
  const { html } = render("shell {output=yaml}", code);
  expect(text(html)).toBe(code);
  expect(html.match(/class="gp"/g)).toHaveLength(2);
  expect(html.match(/class="language-yaml"/g)).toHaveLength(2);
  expect(text(html.split('<span class="language-yaml">')[1])).toStartWith(
    "a: 1\n# Not a command\nb: 2",
  );
  expect(html).toContain('<span class="c1"># Second');
});

test.each([
  ["one command", "$ sq version\nsq v1", "sq version"],
  ["a multi-line command", "$ sq '.actor\n  | .[0:3]'\nactor_id", "sq '.actor\n  | .[0:3]'"],
  ["several commands", "# First\n$ one\n1\n\n# Second\n$ two\n2", "one\ntwo"],
  ["a comment after a command", "$ sq ls    # list sources", "sq ls"],
  ["a heredoc", "$ cat <<EOF\n  # text\nEOF", "cat <<EOF\n  # text\nEOF"],
  ["a line with a $ in quotes", "$ echo 'a\n$ b'", "echo 'a\n$ b'"],
  ["a # in quotes", `$ sq '.a # b' "c # d" # e`, `sq '.a # b' "c # d"`],
  [
    "characters special to HTML",
    `$ sq '.a | where(.b < 1 && .c == "x")'`,
    `sq '.a | where(.b < 1 && .c == "x")'`,
  ],
])("the copy button copies only commands: %s", (_, code, want) => {
  expect(copied(render("shell", code).html)).toBe(want);
});

test("a block without a prompt is all shell", () => {
  const { html } = render("shell", "brew install sq\nsq version");
  expect(html).toContain('data-lang="shell"');
  expect(html).not.toContain('class="gp"');
  expect(html).not.toContain("data-copy");
  expect(outputs(html)).toEqual([]);
});

test("an unknown output language fails the build", () => {
  const { status, log } = render("shell {output=ymal}", "$ sq version\nsq v1");
  expect(status).not.toBe(0);
  expect(log).toContain('no highlighter for output="ymal"');
});

test.each([
  ["ouput=yaml", "ouput"],
  ["hl_lines=[2]", "hl_lines"],
  ['id="demo"', "id"],
])("the attribute %s fails the build", (attr, name) => {
  const { status, log } = render(`shell {${attr}}`, "$ sq version\nsq v1");
  expect(status).not.toBe(0);
  expect(log).toContain(`can't have the attribute "${name}"`);
});

test("a block without a prompt keeps its options", () => {
  const { html, status } = render("shell {hl_lines=[2]}", "one\ntwo");
  expect(status).toBe(0);
  expect(html).toContain('class="line hl"');
});

test("an unclosed quote gives a warning", () => {
  expect(render("shell", "$ echo don't\ndone").log).toContain("unclosed quote");
});
