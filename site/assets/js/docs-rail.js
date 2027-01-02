// The rail on a docs page (layouts/partials/theme/docs-page.html): mark the section in view, and set each
// link's distance from it, which 70-docs.css uses to magnify the links around it and dim the ones far away.
const rail = document.querySelector(".sq-rail nav");

if (rail !== null) {
  const top = rail.querySelector(".sq-rail-top");
  const links = [...rail.querySelectorAll("a")];
  const sections = links
    .filter((link) => link !== top)
    .map((link) => ({
      link,
      heading: document.getElementById(decodeURIComponent(link.hash.slice(1))),
    }))
    .filter((section) => section.heading);

  const reduced = window.matchMedia("(prefers-reduced-motion: reduce)");
  let current = null;

  const update = () => {
    // The last heading above this line is the current section. Near the end of the page, the last
    // headings can't reach a fixed line, so it moves down to the bottom of the window.
    const { scrollHeight } = document.documentElement;
    const left = scrollHeight - window.innerHeight - window.scrollY;
    const line = window.innerHeight * (0.3 + 0.7 * Math.max(0, 1 - left / window.innerHeight));
    const next =
      (window.scrollY >= 8 &&
        sections.findLast(({ heading }) => heading.getBoundingClientRect().top <= line)?.link) ||
      top;
    if (next === current) {
      return;
    }

    const isFirst = current === null;
    current?.removeAttribute("aria-current");
    next.setAttribute("aria-current", "location");
    current = next;

    const at = links.indexOf(next);
    for (const [i, link] of links.entries()) {
      link.dataset.distance = Math.min(Math.abs(i - at), 5);
    }

    // Keep the current link in the middle when the list is taller than the window. Don't use scrollIntoView,
    // which can scroll the page too.
    const { top: linkTop, height } = next.getBoundingClientRect();
    const offset = linkTop + height / 2 - rail.getBoundingClientRect().top - rail.clientHeight / 2;
    rail.scrollTo({
      top: rail.scrollTop + offset,
      behavior: isFirst || reduced.matches ? "instant" : "smooth",
    });
  };

  update();
  window.addEventListener("scroll", update, { passive: true });
  window.addEventListener("resize", update, { passive: true });
}
