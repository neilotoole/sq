// Tabs, from the tabs and formats shortcodes: a click, or an arrow key, shows a tab's panel. If the tab list
// has data-hover, so does pointing at the tab.
const HOVER_DELAY = 70;

for (const tabList of document.querySelectorAll(".sq-tabs [role=tablist]")) {
  const tabs = [...tabList.querySelectorAll("[role=tab]")];

  const show = (tab) => {
    for (const other of tabs) {
      const isShown = other === tab;
      other.setAttribute("aria-selected", isShown);
      other.tabIndex = isShown ? 0 : -1;
      document.getElementById(other.getAttribute("aria-controls")).hidden = !isShown;
    }
    tab.dispatchEvent(new Event("sq:show", { bubbles: true }));
  };

  for (const [i, tab] of tabs.entries()) {
    tab.addEventListener("click", () => {
      show(tab);
      center(tab, tabList);
    });
    tab.addEventListener("keydown", (event) => {
      const step = { ArrowRight: 1, ArrowLeft: -1 }[event.key];
      if (step) {
        event.preventDefault();
        const next = tabs[(i + step + tabs.length) % tabs.length];
        show(next);
        next.focus();
      }
    });
  }

  if ("hover" in tabList.dataset) {
    // Wait a moment, so that crossing the tabs on the way to something else doesn't show each one.
    let timer;
    for (const tab of tabs) {
      tab.addEventListener("pointerenter", (event) => {
        if (event.pointerType === "mouse") {
          timer = setTimeout(show, HOVER_DELAY, tab);
        }
      });
      tab.addEventListener("pointerleave", () => clearTimeout(timer));
    }
  }
}

// Scroll a row of tabs that's wider than the page, to put a tab in the middle.
function center(tab, row) {
  const offset = tab.getBoundingClientRect().left - row.getBoundingClientRect().left;
  row.scrollLeft += offset - (row.clientWidth - tab.offsetWidth) / 2;
}

// On a phone, a section's tabs scroll. Start with the current page's tab in view.
const currentTab = document.querySelector(".sq-section-tabs [aria-current]");
if (currentTab) {
  center(currentTab, currentTab.closest("ul"));
}
