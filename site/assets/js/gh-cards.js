// Show a preview card for a link to a GitHub issue or PR, on hover or keyboard
// focus. The data comes from sq.io, not GitHub. If anything fails, there's no
// card, and the link works as usual.
//
// See also: /layouts/partials/footer/gh-cards.html
//           /assets/scss/components/_gh-cards.scss
//           /scripts/gen-gh-cards.js
import { describe, parseRef, refKey, titleParts } from "./gh-cards-lib.js";

const SHOW_DELAY_MS = 300;
// Long enough to move the pointer from the link to its card.
const HIDE_DELAY_MS = 200;
const EDGE_PX = 8;

// The hourly data, then the copy saved when the site was built.
const SOURCES = ["/gh-cards.json", "/gh-cards-saved.json"];
const FETCH_TIMEOUT_MS = 4000;

const SVG = "http://www.w3.org/2000/svg";

/*!
 * Octicons (https://github.com/primer/octicons)
 *
 * MIT License
 *
 * Copyright (c) 2026 GitHub Inc.
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy
 * of this software and associated documentation files (the "Software"), to deal
 * in the Software without restriction, including without limitation the rights
 * to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
 * copies of the Software, and to permit persons to whom the Software is
 * furnished to do so, subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
 * FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
 * AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
 * LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
 * OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
 * SOFTWARE.
 */
const ICONS = {
  "issue-opened":
    "M8 9.5a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3ZM8 0a8 8 0 1 1 0 16A8 8 0 0 1 8 0ZM1.5 8a6.5 6.5 0 1 0 13 0 6.5 6.5 0 0 0-13 0Z",
  "issue-closed":
    "M11.28 6.78a.75.75 0 0 0-1.06-1.06L7.25 8.69 5.78 7.22a.75.75 0 0 0-1.06 1.06l2 2a.75.75 0 0 0 1.06 0l3.5-3.5ZM16 8A8 8 0 1 1 0 8a8 8 0 0 1 16 0Zm-1.5 0a6.5 6.5 0 1 0-13 0 6.5 6.5 0 0 0 13 0Z",
  skip: "M8 0a8 8 0 1 1 0 16A8 8 0 0 1 8 0ZM1.5 8a6.5 6.5 0 1 0 13 0 6.5 6.5 0 0 0-13 0Zm9.78-2.22-5.5 5.5a.749.749 0 0 1-1.275-.326.749.749 0 0 1 .215-.734l5.5-5.5a.751.751 0 0 1 1.042.018.751.751 0 0 1 .018 1.042Z",
  "git-pull-request":
    "M1.5 3.25a2.25 2.25 0 1 1 3 2.122v5.256a2.251 2.251 0 1 1-1.5 0V5.372A2.25 2.25 0 0 1 1.5 3.25Zm5.677-.177L9.573.677A.25.25 0 0 1 10 .854V2.5h1A2.5 2.5 0 0 1 13.5 5v5.628a2.251 2.251 0 1 1-1.5 0V5a1 1 0 0 0-1-1h-1v1.646a.25.25 0 0 1-.427.177L7.177 3.427a.25.25 0 0 1 0-.354ZM3.75 2.5a.75.75 0 1 0 0 1.5.75.75 0 0 0 0-1.5Zm0 9.5a.75.75 0 1 0 0 1.5.75.75 0 0 0 0-1.5Zm8.25.75a.75.75 0 1 0 1.5 0 .75.75 0 0 0-1.5 0Z",
  "git-pull-request-draft":
    "M3.25 1A2.25 2.25 0 0 1 4 5.372v5.256a2.251 2.251 0 1 1-1.5 0V5.372A2.251 2.251 0 0 1 3.25 1Zm9.5 14a2.25 2.25 0 1 1 0-4.5 2.25 2.25 0 0 1 0 4.5ZM2.5 3.25a.75.75 0 1 0 1.5 0 .75.75 0 0 0-1.5 0ZM3.25 12a.75.75 0 1 0 0 1.5.75.75 0 0 0 0-1.5Zm9.5 0a.75.75 0 1 0 0 1.5.75.75 0 0 0 0-1.5ZM14 7.5a1.25 1.25 0 1 1-2.5 0 1.25 1.25 0 0 1 2.5 0Zm0-4.25a1.25 1.25 0 1 1-2.5 0 1.25 1.25 0 0 1 2.5 0Z",
  "git-pull-request-closed":
    "M3.25 1A2.25 2.25 0 0 1 4 5.372v5.256a2.251 2.251 0 1 1-1.5 0V5.372A2.251 2.251 0 0 1 3.25 1Zm9.5 5.5a.75.75 0 0 1 .75.75v3.378a2.251 2.251 0 1 1-1.5 0V7.25a.75.75 0 0 1 .75-.75Zm-2.03-5.273a.75.75 0 0 1 1.06 0l.97.97.97-.97a.748.748 0 0 1 1.265.332.75.75 0 0 1-.205.729l-.97.97.97.97a.751.751 0 0 1-.018 1.042.751.751 0 0 1-1.042.018l-.97-.97-.97.97a.749.749 0 0 1-1.275-.326.749.749 0 0 1 .215-.734l.97-.97-.97-.97a.75.75 0 0 1 0-1.06ZM2.5 3.25a.75.75 0 1 0 1.5 0 .75.75 0 0 0-1.5 0ZM3.25 12a.75.75 0 1 0 0 1.5.75.75 0 0 0 0-1.5Zm9.5 0a.75.75 0 1 0 0 1.5.75.75 0 0 0 0-1.5Z",
  "git-merge":
    "M5.45 5.154A4.25 4.25 0 0 0 9.25 7.5h1.378a2.251 2.251 0 1 1 0 1.5H9.25A5.734 5.734 0 0 1 5 7.123v3.505a2.25 2.25 0 1 1-1.5 0V5.372a2.25 2.25 0 1 1 1.95-.218ZM4.25 13.5a.75.75 0 1 0 0-1.5.75.75 0 0 0 0 1.5Zm8.5-4.5a.75.75 0 1 0 0-1.5.75.75 0 0 0 0 1.5ZM5 3.25a.75.75 0 1 0 0 .005V3.25Z",
};

async function fetchCards(url) {
  try {
    const res = await fetch(url, { signal: AbortSignal.timeout(FETCH_TIMEOUT_MS) });
    return res.ok ? await res.json() : null;
  } catch (_) {
    return null;
  }
}

// Each source, once it's needed. A page loads a source at most once.
const loaded = new Map();
function loadCards(url) {
  if (!loaded.has(url)) {
    loaded.set(url, fetchCards(url));
  }
  return loaded.get(url);
}

// Find what a link's card says. The hourly data covers the links on master, so it
// can lack a link that's still on the released site, or have an entry that this
// script is too old to show. The saved copy may have a card that works.
async function findCard(link) {
  const key = refKey(link.href);
  for (const url of SOURCES) {
    const data = await loadCards(url);
    const card = data?.cards?.[key];
    // The item is no longer available on GitHub, so don't show an old card for it.
    if (card === null) {
      return null;
    }
    const info = describe(card, data?.checkedAt);
    if (info) {
      return { ...info, title: card.title };
    }
  }
  return null;
}

function element(tag, className, ...children) {
  const el = document.createElement(tag);
  el.className = className;
  // append() adds a string as text, so a title can't add HTML.
  el.append(...children);
  return el;
}

function icon(name) {
  const svg = document.createElementNS(SVG, "svg");
  svg.setAttribute("viewBox", "0 0 16 16");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(SVG, "path");
  path.setAttribute("d", ICONS[name]);
  svg.append(path);
  return svg;
}

// Build the contents of a link's card.
function render(link, info) {
  const { owner, repo, number } = parseRef(link.href);

  const meta = element("div", "gh-card-meta", element("span", "", info.author), " · ", info.date);
  if (info.additions && info.deletions) {
    meta.append(
      " · ",
      element("span", "gh-card-additions", info.additions),
      " ",
      element("span", "gh-card-deletions", info.deletions),
    );
  }

  const body = element(
    "div",
    "gh-card-content",
    element(
      "div",
      "gh-card-header",
      element("span", "gh-card-ref", `${owner}/${repo} #${number}`),
      element("span", `gh-card-state gh-card-${info.state}`, icon(info.icon), info.label),
    ),
    element(
      "div",
      "gh-card-title",
      ...titleParts(info.title).map(({ text, code }) => (code ? element("code", "", text) : text)),
    ),
    meta,
  );
  if (info.note) {
    body.append(element("div", "gh-card-note", info.note));
  }
  return body;
}

// The link whose card is open or about to open, its popover, and the timer that
// opens or closes it. Only one card is open at a time.
let active = null;
let popover = null;
let timer;

function close() {
  clearTimeout(timer);
  // dispose() alone leaves aria-describedby on the link.
  popover?.hide();
  popover?.dispose();
  popover = null;
  active = null;
}

// Whether the reader is still on the link or its card.
function inUse() {
  return active?.matches(":hover, :focus-visible") || popover?.tip?.matches(":hover");
}

function closeSoon() {
  if (inUse()) {
    return;
  }
  clearTimeout(timer);
  timer = setTimeout(() => {
    if (!inUse()) {
      close();
    }
  }, HIDE_DELAY_MS);
}

function openSoon(link) {
  if (active === link && popover) {
    return;
  }
  close();
  active = link;
  // Start loading during the delay, so that the card is usually ready after it.
  const found = findCard(link);
  const attempt = setTimeout(async () => {
    const info = await found;
    // While the data loaded, the reader may have left, or left and come back,
    // which starts another attempt.
    if (timer === attempt && active === link && info) {
      open(link, info);
    }
  }, SHOW_DELAY_MS);
  timer = attempt;
}

function open(link, info) {
  popover = new window.bootstrap.Popover(link, {
    animation: false,
    container: "body",
    content: render(link, info),
    html: true,
    offset: [0, 6],
    placement: "top",
    fallbackPlacements: ["bottom"],
    // Keep the card away from the edges of the window.
    popperConfig: (config) => ({
      ...config,
      modifiers: [
        ...config.modifiers,
        { name: "preventOverflow", options: { padding: EDGE_PX } },
        { name: "flip", options: { padding: EDGE_PX } },
      ],
    }),
    template: '<div class="gh-card" role="tooltip"><div class="popover-body"></div></div>',
    trigger: "manual",
  });
  popover.show();
  popover.tip.addEventListener("pointerleave", closeSoon);
}

for (const link of document.querySelectorAll('a[href*="github.com/" i]')) {
  if (!refKey(link.href)) {
    continue;
  }
  link.addEventListener("pointerenter", (event) => {
    // A tap follows the link.
    if (event.pointerType !== "touch") {
      openSoon(link);
    }
  });
  link.addEventListener("pointerleave", closeSoon);
  link.addEventListener("focus", () => {
    // Not after a click, which would leave a card open.
    if (link.matches(":focus-visible")) {
      openSoon(link);
    }
  });
  link.addEventListener("blur", closeSoon);
  link.addEventListener("click", close);
}

// When a drag starts, Chrome says that the pointer left while the link still
// matches :hover, so closeSoon() would leave the card open.
document.addEventListener("dragstart", close);

document.addEventListener("keydown", (event) => {
  if (event.key === "Escape") {
    close();
  }
});
