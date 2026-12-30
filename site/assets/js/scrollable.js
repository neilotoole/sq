// Let the keyboard scroll a code block or table that's wider than its box. The browser gives the focus only
// to an element with a tabindex, and a block that fits doesn't need it.
const observer = new ResizeObserver((entries) => {
  for (const { target } of entries) {
    if (target.scrollWidth > target.clientWidth) {
      target.tabIndex = 0;
    } else {
      target.removeAttribute("tabindex");
    }
  }
});

for (const el of document.querySelectorAll("pre.chroma > code, .sq-prose table")) {
  observer.observe(el);
}
