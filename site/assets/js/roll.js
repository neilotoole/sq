// The home page's query. Its source rolls from one database or format to the next, while the logo of each one
// lights up below, and the rest of the query stays still. Now and then the whole query rolls to a join across
// two sources, and both of their logos light up.
const HOLD = 2800;
const JOIN_HOLD = 4800;
const ROLL = 650;
const EASE = "cubic-bezier(0.45, 0, 0.15, 1)";

const query = document.querySelector(".sq-query");
const logos = document.querySelector(".sq-logos");

if (query && logos) {
  const section = query.parentElement;
  const tabs = [...logos.children];
  const lines = [...query.children];
  const slots = Object.fromEntries(
    [...query.querySelectorAll("[data-roll]")].map((el) => [el.dataset.roll, el]),
  );
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");

  // What to roll through: each logo, in order, with each join after the logo that it names.
  const frames = tabs.map((tab) => ({ line: lines[0], lit: [tab] }));
  for (const line of lines.slice(1)) {
    const { after, handles } = line.dataset;
    const lit = handles
      .split(" ")
      .map((handle) => tabs.find((tab) => tab.dataset.handle === handle));
    frames.splice(frames.findIndex(({ lit: [tab] }) => tab.textContent.trim() === after) + 1, 0, {
      line,
      lit,
    });
  }

  let current = 0;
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
    for (const line of lines) {
      for (const animation of line.getAnimations()) {
        animation.cancel();
      }
      line.hidden = line !== old && line !== next;
    }
    // On a narrow page, a query is a tall list. Don't move it by its whole height.
    move(old, next, `${Math.min(query.offsetHeight, 90)}px`, ROLL).onfinish = () => {
      old.hidden = true;
    };
  };

  const show = (i) => {
    const old = frames[current].line;
    const { line, lit } = frames[i];
    current = i;
    if (line === lines[0]) {
      // If the whole query is about to roll in, it already has its text.
      const duration = line === old ? ROLL : 0;
      const { handle, table, option = "" } = lit[0].dataset;
      rollText(slots.handle, handle, duration);
      rollText(slots.table, table, duration);
      rollText(slots.option, option, duration);
      rollText(slots.format, option && `As ${lit[0].textContent.trim()}`, duration);
    }
    if (line !== old) {
      rollLine(old, line);
    }
    for (const tab of tabs) {
      tab.toggleAttribute("data-live", lit.includes(tab));
    }
  };

  const schedule = () => {
    clearTimeout(timer);
    if (!paused.size && !reduced.matches) {
      timer = setTimeout(
        () => {
          show((current + 1) % frames.length);
          follow(frames[current].lit[0], logos);
          schedule();
        },
        frames[current].line === lines[0] ? HOLD : JOIN_HOLD,
      );
    }
  };

  const pause = (reason, isPaused) => {
    if (paused.has(reason) !== isPaused) {
      paused[isPaused ? "add" : "delete"](reason);
      schedule();
    }
  };

  new IntersectionObserver(([entry]) => pause("hidden", !entry.isIntersecting), {
    threshold: 0.6,
  }).observe(query);
  // One thing moves at a time: wait while the recording at the top of the page plays (casts.js).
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
  logos.addEventListener("sq:show", ({ target }) => {
    show(frames.findIndex(({ line, lit }) => line === lines[0] && lit[0] === target));
  });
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
