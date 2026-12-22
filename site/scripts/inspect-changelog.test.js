const { expect, test } = require("bun:test");
const { fragment } = require("./inspect-changelog.js");

function report(before, after, rev = "rev2") {
  return (
    [
      "## JSON Schema comparison for `sq inspect`",
      "`old` ([rev1 catalog](" +
        before +
        "schemacatalog.json)) to `new` ([" +
        rev +
        " catalog](" +
        after +
        "schemacatalog.json))",
      "Structural changes in 1 of 6 schemas.",
      "### `sq inspect` (`table`)",
      "| Field | Change | [Before](" +
        before +
        "cmd/inspect/inspect--table.schema.json) | [After](" +
        after +
        "cmd/inspect/inspect--table.schema.json) |\n" +
        "| --- | --- | --- | --- |\n| `columns[].position` | Minimum | `0` | `1` |",
    ].join("\n\n") + "\n"
  );
}

const released = report("https://sq.io/jsonschema/rev1/", "https://sq.io/jsonschema/rev2/");
const preview = report(
  "https://github.com/neilotoole/sq/blob/abc/jsonschema/",
  "./jsonschema/",
  "dev",
);

test("development preview matches the release tables without standalone report headings", () => {
  const result = fragment(released);
  expect(fragment(preview, "rev2")).toBe(result);
  expect(result).toContain("**`sq inspect` (`table`)**");
  expect(result).toContain(released.slice(released.indexOf("| Field |")));
  expect(result).not.toContain("catalog");
  expect(result).not.toContain("##");
});

test("a behavior-only change can have no table", () => {
  const unchanged =
    released.split("Structural changes")[0] + "No structural changes (6 compared).\n";
  expect(fragment(unchanged)).toContain("No structural changes (6 compared).");
});

test("a checkout that retains the previous revision links both sides to it", () => {
  const local = report(
    "https://github.com/neilotoole/sq/blob/abc/jsonschema/",
    "./jsonschema/",
    "rev1",
  );
  const baseline = "https://sq.io/jsonschema/rev1/";
  expect(fragment(local, "rev1")).toBe(fragment(report(baseline, baseline, "rev1")));
  expect(() => fragment(local, "rev2")).toThrow();
});

test("reject unrelated reports and ambiguous or unpublished links", () => {
  expect(() => fragment(released.replace("sq inspect", "sq ls"))).toThrow();
  expect(() => fragment(preview)).toThrow();
  expect(() => fragment(preview, "latest")).toThrow();
  expect(() => fragment(released, "rev3")).toThrow();
  expect(() => fragment(released.replace("rev1 catalog", "dev catalog"))).toThrow();
});
