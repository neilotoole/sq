/**
 * Install docs POC: right-rail TOC active state + typographic falloff (desktop).
 */
(function () {
  var desktopNav = document.getElementById("install-toc");
  var mobileNav = document.getElementById("install-toc-mobile");
  if (!desktopNav && !mobileNav) {
    return;
  }

  var sectionEls = [];

  function docTop(el) {
    var r = el.getBoundingClientRect();
    return r.top + window.pageYOffset;
  }

  function buildSections() {
    sectionEls = [];
    var root = desktopNav || mobileNav;
    var seen = new Set();
    root.querySelectorAll('a[href^="#"]').forEach(function (link) {
      var href = link.getAttribute("href");
      if (!href || href.length < 2 || seen.has(href)) {
        return;
      }
      seen.add(href);
      var id = href.slice(1);
      var el = document.getElementById(id);
      if (el) {
        sectionEls.push({ el: el, href: href });
      }
    });
  }

  function allLinks() {
    return document.querySelectorAll(
      '#install-toc a[href^="#"], #install-toc-mobile a[href^="#"]'
    );
  }

  function updateActiveNav() {
    if (!sectionEls.length) {
      return;
    }
    var probe = window.pageYOffset + window.innerHeight * 0.32;
    var active = sectionEls[0];
    sectionEls.forEach(function (s) {
      if (docTop(s.el) <= probe) {
        active = s;
      }
    });
    var activeHref = active ? active.href : "";

    allLinks().forEach(function (link) {
      var on = link.getAttribute("href") === activeHref;
      link.classList.toggle("active", on);
    });

    if (!desktopNav) {
      return;
    }

    var desktopLinks = Array.from(
      desktopNav.querySelectorAll('a[href^="#"]')
    );
    var activeIdx = desktopLinks.findIndex(function (a) {
      return a.classList.contains("active");
    });
    desktopLinks.forEach(function (a, i) {
      var dist = activeIdx >= 0 ? Math.abs(i - activeIdx) : 999;
      var fontSize;
      var opacity;
      if (dist === 0) {
        fontSize = "13px";
        opacity = "1";
      } else if (dist === 1) {
        fontSize = "11px";
        opacity = "0.82";
      } else if (dist === 2) {
        fontSize = "9.5px";
        opacity = "0.62";
      } else {
        fontSize = "8px";
        opacity = "0.42";
      }
      a.style.setProperty("font-size", fontSize);
      var op = a.classList.contains("active") ? "1" : opacity;
      a.style.setProperty("opacity", op);
    });
  }

  function init() {
    buildSections();
    if (!sectionEls.length) {
      return;
    }
    updateActiveNav();
    window.addEventListener("scroll", updateActiveNav, { passive: true });
    window.addEventListener("resize", updateActiveNav, { passive: true });
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();
