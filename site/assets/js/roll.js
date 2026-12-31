// The home page's query. Its source rolls from one database or format to the next, while the logo of each one
// lights up below, and the rest of the query stays still.
const HOLD = 1900;
const ROLL = 600;

const query = document.querySelector(".sq-query");
const logos = document.querySelector(".sq-logos");

if (query && logos) {
  const section = query.parentElement;
  const tabs = [...logos.children];
  const slots = Object.fromEntries(
    [...query.querySelectorAll("[data-roll]")].map((el) => [el.dataset.roll, el]),
  );
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");
  let current = 0;
  let timer;
  // The reasons not to roll: the query is out of view, the reader is pointing at something here, or they've
  // chosen a logo.
  const paused = new Set(["hidden"]);

  const roll = (slot, text) => {
    const old = slot.lastElementChild ?? wrap(slot);
    if (old.textContent === text) {
      return;
    }
    const next = document.createElement("span");
    next.textContent = text;
    slot.append(next);
    slot.style.width = `${text.length}ch`;
    old.setAttribute("aria-hidden", "true");
    const timing = {
      duration: reduced.matches ? 0 : ROLL,
      easing: "cubic-bezier(0.45, 0, 0.15, 1)",
      fill: "both",
    };
    old.animate({ transform: ["none", "translateY(-110%)"], opacity: [1, 0] }, timing).onfinish =
      () => old.remove();
    next.animate({ transform: ["translateY(110%)", "none"], opacity: [0, 1] }, timing);
  };

  const show = (i) => {
    current = i;
    const { handle, table, option = "" } = tabs[i].dataset;
    roll(slots.handle, handle);
    roll(slots.table, table);
    roll(slots.option, option);
    roll(slots.format, option && `As ${tabs[i].textContent.trim()}`);
    for (const tab of tabs) {
      tab.toggleAttribute("data-live", tab === tabs[i]);
    }
  };

  const schedule = () => {
    clearTimeout(timer);
    if (!paused.size && !reduced.matches) {
      timer = setTimeout(() => {
        show((current + 1) % tabs.length);
        follow(tabs[current], logos);
        schedule();
      }, HOLD);
    }
  };

  const pause = (reason, isPaused) => {
    paused[isPaused ? "add" : "delete"](reason);
    schedule();
  };

  new IntersectionObserver(([entry]) => pause("hidden", !entry.isIntersecting), {
    threshold: 0.6,
  }).observe(query);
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
  logos.addEventListener("sq:show", (event) => show(tabs.indexOf(event.target)));
}

// The server sends a slot's text on its own. Put it in an element that can move.
function wrap(slot) {
  const span = document.createElement("span");
  span.append(...slot.childNodes);
  slot.append(span);
  slot.style.width = `${span.textContent.length}ch`;
  return span;
}

// On a narrow page the logos scroll sideways. Keep the one that's lit in view.
function follow(tab, row) {
  if (row.scrollWidth > row.clientWidth) {
    const offset = tab.getBoundingClientRect().left - row.getBoundingClientRect().left;
    row.scrollBy({ left: offset - (row.clientWidth - tab.offsetWidth) / 2, behavior: "smooth" });
  }
}
