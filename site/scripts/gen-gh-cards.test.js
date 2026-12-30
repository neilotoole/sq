const { afterAll, beforeAll, expect, test } = require("bun:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { buildQuery, collectRefs, toCards } = require("./gen-gh-cards.js");

let dir;
beforeAll(() => {
  dir = fs.mkdtempSync(path.join(os.tmpdir(), "sq-gh-cards-"));
  fs.mkdirSync(path.join(dir, "sub"));
  fs.writeFileSync(
    path.join(dir, "a.md"),
    "See [#2](https://github.com/neilotoole/sq/pull/2), https://github.com/neilotoole/sq/issues/2,\n" +
      "https://github.com/neilotoole/sq/issues/3.\n" +
      "And <https://github.com/golang/go/issues/1#issuecomment-5>, https://github.com/neilotoole/sq.",
  );
  fs.writeFileSync(
    path.join(dir, "sub", "b.html"),
    '<a href="https://github.com/neilotoole/sq/issues/10">',
  );
});
afterAll(() => fs.rmSync(dir, { recursive: true, force: true }));

const refs = [
  { owner: "golang", repo: "go", number: 1 },
  { owner: "neilotoole", repo: "sq", number: 2 },
  { owner: "neilotoole", repo: "sq", number: 10 },
];

test("collectRefs finds each item once, in order", () => {
  // Only a sentence that ends with its URL links to #3.
  const sentenceEnd = { owner: "neilotoole", repo: "sq", number: 3 };
  expect(collectRefs([dir])).toEqual([refs[0], refs[1], sentenceEnd, refs[2]]);
});

test("buildQuery asks for every item", () => {
  const query = buildQuery(refs);
  expect(query).toContain('r0: repository(owner: "golang", name: "go")');
  expect(query).toContain('r2: repository(owner: "neilotoole", name: "sq")');
  expect(query).toContain("issueOrPullRequest(number: 10)");
});

const author = { login: "alice" };
const times = { createdAt: "2026-01-01T00:00:00Z", closedAt: "2026-01-02T00:00:00Z" };
const issue = (over) => ({
  item: { __typename: "Issue", title: "t", state: "CLOSED", author, ...times, ...over },
});
const pr = (over) => ({
  item: {
    __typename: "PullRequest",
    title: "t",
    state: "OPEN",
    isDraft: false,
    additions: 1,
    deletions: 2,
    author,
    ...times,
    mergedAt: "2026-01-03T00:00:00Z",
    ...over,
  },
});
const one = (node) => toCards([refs[1]], { data: { r0: node } })["neilotoole/sq#2"];

test("toCards maps each state to a state and a date", () => {
  const got = [
    issue({ state: "OPEN" }),
    issue({ stateReason: "COMPLETED" }),
    issue({ stateReason: "NOT_PLANNED" }),
    issue({ stateReason: "DUPLICATE" }),
    pr({}),
    pr({ isDraft: true }),
    pr({ state: "MERGED" }),
    pr({ state: "CLOSED", isDraft: true }),
  ].map((node) => `${one(node).state} ${one(node).date.slice(0, 10)}`);
  expect(got).toEqual([
    "open 2026-01-01",
    "closed 2026-01-02",
    "not_planned 2026-01-02",
    "duplicate 2026-01-02",
    "open 2026-01-01",
    "draft 2026-01-01",
    "merged 2026-01-03",
    "closed 2026-01-02",
  ]);
});

test("toCards keeps line counts for a PR only, and names a deleted author", () => {
  expect(one(pr({ author: null }))).toEqual({
    type: "pr",
    state: "open",
    title: "t",
    author: "ghost",
    date: times.createdAt,
    additions: 1,
    deletions: 2,
  });
  expect(one(issue({}))).not.toHaveProperty("additions");
});

test("toCards marks an item that no longer exists", () => {
  const response = {
    data: { r0: { item: null }, r1: pr({}), r2: null },
    errors: [
      { type: "NOT_FOUND", path: ["r0", "item"], message: "gone" },
      { type: "NOT_FOUND", path: ["r2"], message: "gone" },
    ],
  };
  expect(toCards(refs, response)).toEqual({
    "golang/go#1": null,
    "neilotoole/sq#2": expect.objectContaining({ state: "open" }),
    "neilotoole/sq#10": null,
  });
});

test("toCards marks an item in a repo that refuses access", () => {
  const errors = [{ type: "FORBIDDEN", path: ["r0"], message: "IP allow list" }];
  const response = { data: { r0: null, r1: pr({}), r2: issue({}) }, errors };
  const cards = toCards(refs, response);
  expect(cards["golang/go#1"]).toBeNull();
  expect(cards["neilotoole/sq#2"].type).toBe("pr");
  expect(cards["neilotoole/sq#10"].type).toBe("issue");
  delete errors[0].path;
  expect(() => toCards(refs, response)).toThrow("IP allow list");
});

test("toCards fails on any other error, or if every item is missing", () => {
  const errors = [{ type: "RATE_LIMITED", message: "slow down" }];
  expect(() => toCards(refs, { data: { r1: pr({}) }, errors })).toThrow("slow down");
  expect(() => toCards(refs, { message: "Bad credentials" })).toThrow("Bad credentials");
  expect(() => toCards(refs, { data: { r0: null, r1: null, r2: null } })).toThrow("no cards");
});
