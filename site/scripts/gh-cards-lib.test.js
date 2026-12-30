const { describe: group, expect, test } = require("bun:test");
const { describe, parseRef, refKey, titleParts } = require("../assets/js/gh-cards-lib.js");

// describe() shows dates in the reader's time zone.
process.env.TZ = "UTC";

group("refKey", () => {
  test.each([
    ["https://github.com/neilotoole/sq/pull/2514", "neilotoole/sq#2514"],
    ["https://github.com/neilotoole/sq/issues/2514", "neilotoole/sq#2514"],
    ["https://github.com/neilotoole/sq/pull/2514/files", "neilotoole/sq#2514"],
    ["https://github.com/neilotoole/sq/issues/1622#issuecomment-7712667696", "neilotoole/sq#1622"],
    ["https://github.com/neilotoole/sq/issues/1622?x=y", "neilotoole/sq#1622"],
    ["http://www.github.com/ClickHouse/ClickHouse/issues/7", "clickhouse/clickhouse#7"],
  ])("%s", (url, key) => {
    expect(refKey(url)).toBe(key);
  });

  test.each([
    "https://github.com/neilotoole/sq",
    "https://github.com/neilotoole/sq/issues",
    "https://github.com/neilotoole/sq/issues/12abc",
    "https://github.com/neilotoole/sq/issues/3000000000",
    "https://github.com/neilotoole/sq/discussions/845",
    "https://example.com/github.com/neilotoole/sq/issues/1",
    "/docs/",
  ])("%s has no card", (url) => {
    expect(refKey(url)).toBeNull();
  });
});

test("parseRef keeps the case of the owner and repo", () => {
  expect(parseRef("https://github.com/ClickHouse/ClickHouse/issues/7")).toEqual({
    owner: "ClickHouse",
    repo: "ClickHouse",
    number: 7,
  });
});

group("titleParts", () => {
  test("splits out code between backticks", () => {
    expect(titleParts("Fix `sq inspect` output")).toEqual([
      { text: "Fix ", code: false },
      { text: "sq inspect", code: true },
      { text: " output", code: false },
    ]);
  });

  test("leaves an unmatched backtick and HTML alone", () => {
    expect(titleParts("a ` b <b>")).toEqual([{ text: "a ` b <b>", code: false }]);
  });
});

group("describe", () => {
  const now = new Date("2026-12-30T12:00:00Z");
  const fresh = "2026-12-30T11:17:00Z";
  const date = "2026-12-20T12:00:00Z";
  const pr = { type: "pr", title: "t", author: "alice", date, additions: 1886, deletions: 3577 };
  const issue = { type: "issue", title: "t", author: "alice", date };

  test("a merged PR", () => {
    expect(describe({ ...pr, state: "merged" }, fresh, now)).toEqual({
      state: "merged",
      label: "Merged",
      icon: "git-merge",
      author: "alice",
      date: "merged Dec 20, 2026",
      additions: "+1,886",
      deletions: "-3,577",
      note: null,
    });
  });

  test.each([
    [pr, "open", "Open", "git-pull-request", "opened Dec 20, 2026"],
    [pr, "draft", "Draft", "git-pull-request-draft", "opened Dec 20, 2026"],
    [pr, "closed", "Closed", "git-pull-request-closed", "closed Dec 20, 2026"],
    [issue, "open", "Open", "issue-opened", "opened Dec 20, 2026"],
    [issue, "closed", "Closed", "issue-closed", "closed Dec 20, 2026"],
    [issue, "not_planned", "Closed as not planned", "skip", "closed Dec 20, 2026"],
    [issue, "duplicate", "Closed as duplicate", "skip", "closed Dec 20, 2026"],
  ])("%o %s", (card, state, label, icon, when) => {
    const got = describe({ ...card, state }, fresh, now);
    expect([got.label, got.icon, got.date]).toEqual([label, icon, when]);
  });

  test("an issue has no line counts", () => {
    const got = describe({ ...issue, state: "open" }, fresh, now);
    expect([got.additions, got.deletions]).toEqual([null, null]);
  });

  test("only an open item says when old data was checked", () => {
    const old = "2026-12-28T12:00:00Z";
    expect(describe({ ...issue, state: "open" }, old, now).note).toBe("Status as of Dec 28, 2026");
    expect(describe({ ...pr, state: "draft" }, old, now).note).toBe("Status as of Dec 28, 2026");
    expect(describe({ ...issue, state: "closed" }, old, now).note).toBeNull();
    expect(describe({ ...issue, state: "open" }, fresh, now).note).toBeNull();
  });

  test.each([
    ["no entry", null],
    ["an unknown state", { ...issue, state: "new-state" }],
    ["no title", { ...issue, state: "open", title: undefined }],
    ["no author", { ...issue, state: "open", author: undefined }],
    ["no date", { ...issue, state: "open", date: undefined }],
    ["an invalid date", { ...issue, state: "open", date: "soon" }],
    ["a number for a date", { ...issue, state: "open", date: 2026 }],
  ])("%s has no card", (_, card) => {
    expect(describe(card, fresh, now)).toBeNull();
  });
});
