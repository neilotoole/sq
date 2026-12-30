// The parts of the GitHub link cards that don't need a browser. gh-cards.js
// shows the cards, and scripts/gen-gh-cards.js collects their data.

// At most nine digits, because GitHub rejects a whole query that has a number too
// big for a 32-bit integer.
const REF =
  /^https?:\/\/(?:www\.)?github\.com\/([\w.-]+)\/([\w.-]+)\/(?:issues|pull)\/(\d{1,9})(?=[/?#]|$)/i;

const DAY_MS = 24 * 60 * 60 * 1000;

// Parse the URL of a GitHub issue or PR. Returns null for any other URL.
export function parseRef(url) {
  const match = REF.exec(url);
  return match && { owner: match[1], repo: match[2], number: Number(match[3]) };
}

// The key of an issue or PR in gh-cards.json. GitHub numbers a repo's issues
// and PRs together, and ignores case in the names.
export function refKey(url) {
  const ref = parseRef(url);
  return ref && `${ref.owner}/${ref.repo}#${ref.number}`.toLowerCase();
}

// Split a title into plain text and the code between backticks.
export function titleParts(title) {
  return title
    .split(/(`[^`]+`)/)
    .filter(Boolean)
    .map((text) =>
      /^`[^`]+`$/.test(text) ? { text: text.slice(1, -1), code: true } : { text, code: false },
    );
}

// Each state's label, the verb for its date, and its icon on a PR and an issue.
const STATES = {
  open: ["Open", "opened", "git-pull-request", "issue-opened"],
  draft: ["Draft", "opened", "git-pull-request-draft"],
  merged: ["Merged", "merged", "git-merge"],
  closed: ["Closed", "closed", "git-pull-request-closed", "issue-closed"],
  not_planned: ["Closed as not planned", "closed", null, "skip"],
  duplicate: ["Closed as duplicate", "closed", null, "skip"],
};

function formatDate(date) {
  return new Date(date).toLocaleDateString("en-US", { dateStyle: "medium" });
}

function formatCount(sign, count) {
  return Number.isInteger(count) ? sign + count.toLocaleString("en-US") : null;
}

// What a card says. Returns null for a card this can't show. The released site can
// have an older version of this file than the one that master's data is written for.
export function describe(card, checkedAt, now = new Date()) {
  if (
    typeof card?.title !== "string" ||
    typeof card.author !== "string" ||
    typeof card.date !== "string" ||
    Number.isNaN(Date.parse(card.date)) ||
    !Object.hasOwn(STATES, card.state)
  ) {
    return null;
  }
  const [label, verb, prIcon, issueIcon] = STATES[card.state];
  const canChange = card.state === "open" || card.state === "draft";
  return {
    state: card.state,
    label,
    icon: card.type === "pr" ? prIcon : issueIcon,
    author: card.author,
    date: `${verb} ${formatDate(card.date)}`,
    additions: formatCount("+", card.additions),
    deletions: formatCount("-", card.deletions),
    note:
      canChange && now - new Date(checkedAt) > DAY_MS
        ? `Status as of ${formatDate(checkedAt)}`
        : null,
  };
}
