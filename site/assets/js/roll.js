// The home page's query. Its source rolls from one database or format to the next, while the logo of each one
// lights up below, and the rest of the query stays still. At the logos that have a join, the whole query rolls
// to it once, and then only the join's two sources roll, with both of their logos lit.
const HOLD = 2400;
const JOIN_HOLD = 3200;
// A join has more to read when it first appears.
const FIRST_JOIN_HOLD = 4600;
const ROLL = 650;
// How much of the query has to be in view for it to roll.
const IN_VIEW = 0.6;
const EASE = "cubic-bezier(0.45, 0, 0.15, 1)";

const query = document.querySelector(".sq-query");
const logos = document.querySelector(".sq-logos");

if (query && logos) {
  const section = query.parentElement;
  const tabs = [...logos.children];
  const [readLine, joinLine] = query.children;
  const slots = Object.fromEntries(
    [...query.querySelectorAll("[data-roll]")].map((el) => [el.dataset.roll, el]),
  );
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");

  let current = 0;
  let line = readLine;
  let hold = HOLD;
  let timer;
  // The reasons not to roll: the query is out of view, a recording is playing, the reader is pointing at
  // something here, or they've chosen a logo.
  const paused = new Set(["hidden"]);

  const move = (old, next, distance, duration) => {
    const timing = { duration: reduced.matches ? 0 : duration, easing: EASE, fill: "both" };
    next.animate({ transform: [`translateY(${distance})`, "none"], opacity: [0, 1] }, timing);
    return old.animate(
      { transform: ["none", `translateY(-${distance})`], opacity: [1, 0] },
      timing,
    );
  };

  const rollText = (slot, text, duration) => {
    const old = slot.lastElementChild ?? wrap(slot);
    if (old.textContent === text) {
      return;
    }
    const next = document.createElement("span");
    next.textContent = text;
    slot.append(next);
    slot.style.width = `${text.length}ch`;
    old.setAttribute("aria-hidden", "true");
    move(old, next, "110%", duration).onfinish = () => old.remove();
  };

  const rollLine = (old, next) => {
    for (const animation of [old, next].flatMap((el) => el.getAnimations())) {
      animation.cancel();
    }
    next.hidden = false;
    // On a narrow page, a query is a tall list. Don't move it by its whole height.
    move(old, next, `${Math.min(query.offsetHeight, 90)}px`, ROLL).onfinish = () => {
      old.hidden = true;
    };
  };

  // Show a logo's query, or its join if it has one and withJoin is true.
  const show = (tab, withJoin) => {
    const { handle, table, option = "", join, joinHandle, joinTable } = tab.dataset;
    const isJoin = withJoin && join !== undefined;
    const next = isJoin ? joinLine : readLine;
    const texts = isJoin
      ? { left: handle, right: joinHandle, rightTable: joinTable }
      : { handle, table, option, format: option && `As ${tab.textContent.trim()}` };
    for (const [name, text] of Object.entries(texts)) {
      // If the whole query is about to roll in, it already has its text.
      rollText(slots[name], text, next === line ? ROLL : 0);
    }
    hold = isJoin ? JOIN_HOLD : HOLD;
    if (next !== line) {
      hold = isJoin ? FIRST_JOIN_HOLD : HOLD;
      rollLine(line, next);
      line = next;
    }
    current = tabs.indexOf(tab);
    // The formats that sq only writes have the handle of the database in their example, which comes first.
    const joined = isJoin && tabs.find((other) => other.dataset.handle === join);
    for (const other of tabs) {
      other.toggleAttribute("data-live", other === tab || other === joined);
    }
  };

  const schedule = () => {
    clearTimeout(timer);
    if (!paused.size && !reduced.matches) {
      timer = setTimeout(() => {
        show(tabs[(current + 1) % tabs.length], true);
        follow(tabs[current], logos);
        schedule();
      }, hold);
    }
  };

  const pause = (reason, isPaused) => {
    if (paused.has(reason) !== isPaused) {
      paused[isPaused ? "add" : "delete"](reason);
      schedule();
    }
  };

  // In some browsers, isIntersecting is true as soon as any of the query is in view, whatever the threshold.
  new IntersectionObserver(
    (entries) => pause("hidden", entries.at(-1).intersectionRatio < IN_VIEW),
    { threshold: IN_VIEW },
  ).observe(query);
  // One thing moves at a time: wait while a recording that plays by itself does so (casts.js).
  document.addEventListener("sq:cast", ({ target }) =>
    pause("recording", target.hasAttribute("data-playing")),
  );
  section.addEventListener(
    "pointerenter",
    (event) => event.pointerType === "mouse" && pause("pointer", true),
  );
  section.addEventListener("pointerleave", () => pause("pointer", false));
  section.addEventListener("focusin", () => pause("focus", true));
  section.addEventListener("focusout", () => pause("focus", false));
  logos.addEventListener("pointerdown", () => pause("chosen", true));
  logos.addEventListener("keydown", () => pause("chosen", true));
  query.addEventListener("click", () => pause("chosen", !paused.has("chosen")));
  reduced.addEventListener("change", schedule);

  // tabs.js shows an example when the reader points at its logo or chooses it. Show its source here too.
  logos.addEventListener("sq:show", ({ target }) => show(target, false));
}

// The server sends a slot's text on its own. Put it in an element that can move.
function wrap(slot) {
  const span = document.createElement("span");
  span.append(...slot.childNodes);
  slot.append(span);
  slot.style.width = `${span.textContent.length}ch`;
  return span;
}

// On a phone the logos scroll sideways. Keep the one that's lit in view.
function follow(tab, row) {
  if (row.scrollWidth > row.clientWidth) {
    const offset = tab.getBoundingClientRect().left - row.getBoundingClientRect().left;
    row.scrollBy({ left: offset - (row.clientWidth - tab.offsetWidth) / 2, behavior: "smooth" });
  }
}
