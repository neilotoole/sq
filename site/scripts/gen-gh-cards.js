/**
 * Write the data for the cards that sq.io shows for links to GitHub issues and
 * PRs: one card for each issue or PR that the site links to.
 *
 * Usage: GITHUB_TOKEN=... bun scripts/gen-gh-cards.js OUT.json
 *
 * Run hourly by .github/workflows/site-gh-cards.yml. On any failure, it exits
 * with an error and writes nothing, so the published file stays as it was.
 */

const fs = require("node:fs");
const path = require("node:path");
const { parseRef, refKey } = require("../assets/js/gh-cards-lib.js");

const GRAPHQL_URL = "https://api.github.com/graphql";
const FETCH_TIMEOUT_MS = 30_000;
const SITE_DIR = path.join(__dirname, "..");
const LINK_DIRS = ["content", "layouts"].map((dir) => path.join(SITE_DIR, dir));

const ITEM_FIELDS = `
  __typename
  ... on Issue { title state stateReason createdAt closedAt author { login } }
  ... on PullRequest {
    title state isDraft createdAt closedAt mergedAt additions deletions author { login }
  }`;

/**
 * Find the issues and PRs that the files in some directories link to.
 * @param {string[]} dirs
 * @returns {{ owner: string, repo: string, number: number }[]} Each item once, in order.
 */
function collectRefs(dirs) {
  const refs = new Map();
  for (const dir of dirs) {
    for (const name of fs.readdirSync(dir, { recursive: true })) {
      const file = path.join(dir, name);
      if (!/\.(md|html)$/.test(name) || !fs.statSync(file).isFile()) {
        continue;
      }
      const text = fs.readFileSync(file, "utf8");
      for (const [url] of text.matchAll(/https?:\/\/(?:www\.)?github\.com\/[\w./-]+/gi)) {
        // Drop the period of a sentence that ends with a URL.
        const ref = parseRef(url.replace(/\.+$/, ""));
        if (ref) {
          refs.set(keyOf(ref), ref);
        }
      }
    }
  }
  return [...refs.values()].sort(
    (a, b) => a.owner.localeCompare(b.owner) || a.repo.localeCompare(b.repo) || a.number - b.number,
  );
}

function keyOf({ owner, repo, number }) {
  return refKey(`https://github.com/${owner}/${repo}/issues/${number}`);
}

/**
 * Build one GraphQL query for all the items. Item N is at rN.item.
 * @param {ReturnType<typeof collectRefs>} refs
 * @returns {string}
 */
function buildQuery(refs) {
  const items = refs.map(
    ({ owner, repo, number }, i) =>
      `r${i}: repository(owner: ${JSON.stringify(owner)}, name: ${JSON.stringify(repo)}) {` +
      ` item: issueOrPullRequest(number: ${number}) { ...card } }`,
  );
  return `query {\n${items.join("\n")}\n}\nfragment card on IssueOrPullRequest {${ITEM_FIELDS}\n}`;
}

function toCard(item) {
  const isPR = item.__typename === "PullRequest";
  let state = item.state.toLowerCase();
  let date = item.closedAt;
  if (state === "merged") {
    date = item.mergedAt;
  } else if (state === "open") {
    date = item.createdAt;
    state = item.isDraft ? "draft" : "open";
  } else if (item.stateReason === "NOT_PLANNED" || item.stateReason === "DUPLICATE") {
    state = item.stateReason.toLowerCase();
  }
  return {
    type: isPR ? "pr" : "issue",
    state,
    title: item.title,
    // GitHub shows a deleted user as "ghost".
    author: item.author?.login ?? "ghost",
    date,
    ...(isPR && { additions: item.additions, deletions: item.deletions }),
  };
}

/**
 * Turn GitHub's response into cards. An item that no longer exists, or that's in
 * a repo that refuses access, is null, so that sq.io doesn't show an old card for it.
 * @param {ReturnType<typeof collectRefs>} refs - As passed to buildQuery.
 * @param {any} response
 * @returns {Record<string, object | null>} Cards by key; see refKey.
 * @throws {Error} If GitHub reports any other error, or returns no cards.
 */
function toCards(refs, response) {
  const errors = (response.errors ?? []).filter(
    // An error with a path is about one item.
    ({ type, path }) => !(path && (type === "NOT_FOUND" || type === "FORBIDDEN")),
  );
  if (errors.length > 0 || !response.data) {
    const messages = errors.map(({ message }) => message);
    throw new Error(`GitHub query failed: ${messages.join("; ") || response.message}`);
  }
  const cards = {};
  refs.forEach((ref, i) => {
    const item = response.data[`r${i}`]?.item;
    cards[keyOf(ref)] = item ? toCard(item) : null;
    if (!item) {
      console.warn(`gen-gh-cards: ${keyOf(ref)} isn't available; it won't have a card`);
    }
  });
  if (!Object.values(cards).some(Boolean)) {
    throw new Error("GitHub returned no cards");
  }
  return cards;
}

async function main(outFile) {
  const token = process.env.GITHUB_TOKEN || process.env.GH_TOKEN;
  if (!outFile || !token) {
    throw new Error("usage: GITHUB_TOKEN=... bun scripts/gen-gh-cards.js OUT.json");
  }
  const refs = collectRefs(LINK_DIRS);
  const res = await fetch(GRAPHQL_URL, {
    method: "POST",
    headers: { Authorization: `Bearer ${token}`, "User-Agent": "sq-site-gh-cards" },
    body: JSON.stringify({ query: buildQuery(refs) }),
    signal: AbortSignal.timeout(FETCH_TIMEOUT_MS),
  });
  if (!res.ok) {
    throw new Error(`GitHub query failed: ${res.status} ${res.statusText}`);
  }
  const cards = toCards(refs, await res.json());
  const data = { checkedAt: new Date().toISOString(), cards };
  fs.writeFileSync(outFile, `${JSON.stringify(data, null, 1)}\n`);
  const count = Object.values(cards).filter(Boolean).length;
  console.log(`gen-gh-cards: wrote ${count} cards for ${refs.length} links to ${outFile}`);
}

if (require.main === module) {
  main(process.argv[2]).catch((err) => {
    console.error(`gen-gh-cards: ${err.message}`);
    process.exitCode = 1;
  });
}

module.exports = { buildQuery, collectRefs, toCards };
