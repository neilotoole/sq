// The docs navigation rail (layouts/partials/theme/docs-nav.html): mark the section in view, and set
// each link's distance from it, which 70-docs.css uses to make closer links larger and stronger.
(() => {
  const rail = document.querySelector(".sq-rail");
  const page = rail?.querySelector('[aria-current="page"]');
  if (!page) {
    return;
  }

  const links = [...rail.querySelectorAll("a")];
  const sections = links
    .filter((link) => link.getAttribute("href").startsWith("#"))
    .map((link) => ({
      link,
      heading: document.getElementById(decodeURIComponent(link.hash.slice(1))),
    }))
    .filter((section) => section.heading);

  let current = null;

  function update() {
    // The last heading above this line is the current section. Near the end of the page, the last
    // headings can't reach a fixed line, so it moves down to the bottom of the window.
    const { scrollHeight } = document.documentElement;
    const left = scrollHeight - window.innerHeight - window.scrollY;
    const line = window.innerHeight * (0.35 + 0.65 * Math.max(0, 1 - left / window.innerHeight));
    const atTop = window.scrollY < 8;
    const next = atTop
      ? page
      : (sections.findLast(({ heading }) => heading.getBoundingClientRect().top <= line)?.link ??
        page);
    if (next === current) {
      return;
    }

    current?.classList.remove("is-current");
    next.classList.add("is-current");
    current = next;

    const at = links.indexOf(next);
    for (const [i, link] of links.entries()) {
      link.dataset.distance = Math.min(Math.abs(i - at), 3);
    }

    // Keep the current link in view when the rail is taller than the window. Don't use
    // scrollIntoView, which can scroll the page too.
    const top = next.getBoundingClientRect().top - rail.getBoundingClientRect().top;
    if (top < 60 || top > rail.clientHeight - 60) {
      rail.scrollTop += top - rail.clientHeight / 2;
    }
  }

  update();
  window.addEventListener("scroll", update, { passive: true });
  window.addEventListener("resize", update, { passive: true });
})();
