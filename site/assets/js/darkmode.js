const mode = document.getElementById("mode");

if (mode !== null) {
  const root = document.documentElement;

  // The button's label says what a click does.
  const setDark = (dark) => {
    root.toggleAttribute("data-dark-mode", dark);
    mode.setAttribute("aria-label", dark ? "Switch to light theme" : "Switch to dark theme");
  };

  const saveDark = (dark) => {
    localStorage.setItem("theme", dark ? "dark" : "light");
    setDark(dark);
  };

  window
    .matchMedia("(prefers-color-scheme: dark)")
    .addEventListener("change", (event) => saveDark(event.matches));

  mode.addEventListener("click", () => saveDark(!root.hasAttribute("data-dark-mode")));

  setDark(localStorage.getItem("theme") === "dark");
}
