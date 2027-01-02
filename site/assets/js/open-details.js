// Open the collapsed <details> that the URL's #fragment points into. Browsers
// don't do this if the target is the heading in the <summary>, as on
// /docs/inspect/changelog, because that heading is already visible.
function openDetailsForHash() {
  const target = document.getElementById(decodeURIComponent(location.hash.slice(1)));
  let opened = false;
  for (let el = target?.closest("details"); el; el = el.parentElement.closest("details")) {
    opened ||= !el.open;
    el.open = true;
  }
  if (opened) target.scrollIntoView();
}

window.addEventListener("hashchange", openDetailsForHash);
openDetailsForHash();
