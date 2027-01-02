// Draw each ```mermaid code block as a diagram, in the site's current theme.
//
// See also: /layouts/_default/_markup/render-codeblock-mermaid.html
//           /layouts/partials/footer/mermaid.html
const lib = document.currentScript.dataset.lib;
const root = document.documentElement;

const diagrams = Array.from(document.querySelectorAll("pre.mermaid"), (el, i) => ({
  el,
  id: `mermaid-${i}`,
  source: el.textContent,
}));

async function draw(mermaid) {
  const fontFamily = getComputedStyle(document.body).fontFamily;
  // Mermaid measures the text to size its boxes, so it needs the font first.
  await document.fonts.load(`16px ${fontFamily}`).catch(() => {});

  mermaid.initialize({
    startOnLoad: false,
    // On a syntax error, throw without also adding an error diagram to the page.
    suppressErrorRendering: true,
    theme: root.hasAttribute("data-dark-mode") ? "dark" : "default",
    // The dark theme's own label background is too light to read the label on.
    themeVariables: root.hasAttribute("data-dark-mode") ? { edgeLabelBackground: "#333" } : {},
    fontFamily,
  });

  for (const { el, id, source } of diagrams) {
    try {
      const { svg } = await mermaid.render(id, source);
      el.innerHTML = svg;
      el.classList.add("mermaid-drawn");
    } catch (err) {
      showSource(el, err);
    }
  }
}

function showSource(el, err) {
  console.error("Can't draw Mermaid diagram:", err);
  el.classList.add("mermaid-failed");
}

import(lib).then(
  ({ default: mermaid }) => {
    // Draw again when the theme changes, after any drawing in progress.
    let drawing = draw(mermaid);
    new MutationObserver(() => {
      drawing = drawing.then(() => draw(mermaid));
    }).observe(root, { attributeFilter: ["data-dark-mode"] });
  },
  (err) => {
    for (const { el } of diagrams) {
      showSource(el, err);
    }
  },
);
