// Install page theme: highlight the current section in the table of contents. In the desktop rail,
// links get smaller and fainter the further they are from the current one.
(() => {
  const desktopNav = document.getElementById("install-toc");
  const mobileNav = document.getElementById("install-toc-mobile");
  const nav = desktopNav ?? mobileNav;
  if (!nav) {
    return;
  }

  // By distance from the current section. The last entry is for all the others.
  const falloff = [
    { fontSize: "13px", opacity: "1" },
    { fontSize: "11px", opacity: "0.82" },
    { fontSize: "9.5px", opacity: "0.62" },
    { fontSize: "8px", opacity: "0.42" },
  ];

  const sections = [...nav.querySelectorAll('a[href^="#"]')]
    .map((link) => ({
      href: link.getAttribute("href"),
      heading: document.getElementById(decodeURIComponent(link.hash.slice(1))),
    }))
    .filter((section) => section.heading);
  if (!sections.length) {
    return;
  }

  const desktopLinks = [...(desktopNav?.querySelectorAll('a[href^="#"]') ?? [])];
  const mobileLinks = [...(mobileNav?.querySelectorAll('a[href^="#"]') ?? [])];

  function update() {
    const line = window.innerHeight * 0.32;
    const current =
      sections.findLast((section) => section.heading.getBoundingClientRect().top <= line) ??
      sections[0];

    for (const link of [...desktopLinks, ...mobileLinks]) {
      link.classList.toggle("active", link.getAttribute("href") === current.href);
    }

    const currentIndex = desktopLinks.findIndex((link) => link.classList.contains("active"));
    for (const [i, link] of desktopLinks.entries()) {
      const distance = Math.min(Math.abs(i - currentIndex), falloff.length - 1);
      Object.assign(link.style, falloff[distance]);
    }
  }

  update();
  window.addEventListener("scroll", update, { passive: true });
  window.addEventListener("resize", update, { passive: true });
})();
