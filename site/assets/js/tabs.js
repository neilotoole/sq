// The tabs shortcode: a click, or an arrow key, shows a tab's panel.
for (const tabList of document.querySelectorAll(".sq-tabs [role=tablist]")) {
  const tabs = [...tabList.querySelectorAll("[role=tab]")];

  const show = (tab) => {
    for (const other of tabs) {
      const isShown = other === tab;
      other.setAttribute("aria-selected", isShown);
      other.tabIndex = isShown ? 0 : -1;
      document.getElementById(other.getAttribute("aria-controls")).hidden = !isShown;
    }
  };

  for (const [i, tab] of tabs.entries()) {
    tab.addEventListener("click", () => show(tab));
    tab.addEventListener("keydown", (event) => {
      const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[event.key];
      if (step) {
        event.preventDefault();
        const next = tabs[(i + step + tabs.length) % tabs.length];
        show(next);
        next.focus();
      }
    });
  }
}

// On a phone, a section's tabs scroll. Start with the current page's tab in view.
const currentTab = document.querySelector(".sq-section-tabs [aria-current]");
if (currentTab) {
  const list = currentTab.closest("ul");
  list.scrollLeft = currentTab.offsetLeft - (list.clientWidth - currentTab.offsetWidth) / 2;
}
