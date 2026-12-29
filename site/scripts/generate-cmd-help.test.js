const { expect, test } = require("bun:test");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

test("command help uses a temporary configuration for driver ls", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "sq-help-"));
  try {
    // The generator replaces help files in its own directory.
    const script = "generate-cmd-help.sh";
    fs.copyFileSync(path.join(__dirname, "../content/en/docs/cmd", script), path.join(dir, script));
    const config = path.join(dir, "user config");
    fs.mkdirSync(config);
    fs.writeFileSync(
      path.join(dir, "sq"),
      `#!/bin/sh
case "$1 $2" in
  "driver ls") test -d "$SQ_CONFIG" && echo "$SQ_CONFIG" > used-config ;;
  "config ls") echo '[]' ;;
esac
`,
      { mode: 0o755 },
    );

    execFileSync("bash", [script], {
      cwd: dir,
      env: { ...process.env, PATH: `${dir}:${process.env.PATH}`, SQ_CONFIG: config, TMPDIR: dir },
    });

    const used = fs.readFileSync(path.join(dir, "used-config"), "utf8").trim();
    expect(used).not.toBe(config);
    expect(used).not.toBe("");
    expect(fs.existsSync(used)).toBe(false);
    expect(fs.existsSync(config)).toBe(true);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
