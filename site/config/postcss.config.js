const autoprefixer = require("autoprefixer");
const purgecss = require("@fullhuman/postcss-purgecss");
const whitelister = require("purgecss-whitelister");

module.exports = {
  plugins: [
    autoprefixer(),
    purgecss({
      content: ["./layouts/**/*.html", "./content/**/*.md"],
      safelist: [
        "lazyloaded",
        "table",
        "thead",
        "tbody",
        "tr",
        "th",
        "td",
        "h5",
        "alert-link",
        "container-xxl",
        "container-fluid",
        "offcanvas-backdrop",
        "img-fluid",
        "lazyload",
        "blur-up",
        "figcaption",
        ...whitelister([
          "./assets/scss/components/_alerts.scss",
          "./assets/scss/components/_asciinema-theme-nord.scss",
          "./assets/scss/components/_buttons.scss",
          "./assets/scss/components/_code.scss",
          "./assets/scss/components/_copy-button.scss",
          "./assets/scss/components/_diagrams.scss",
          "./assets/scss/components/_gh-cards.scss",
          "./assets/scss/components/_mermaid.scss",
          "./assets/scss/components/_syntax.scss",
          "./assets/scss/components/_syntax-dark.scss",
          "./assets/scss/components/_search.scss",
          "./assets/scss/common/_dark.scss",
          "./assets/scss/common/_fonts.scss",
          "./assets/scss/common/_global.scss",
          "./assets/scss/common/_variables.scss",
          "./node_modules/bootstrap/scss/_dropdown.scss",
          "./node_modules/katex/dist/katex.css",
          "./assets/scss/common/_custom.scss",
        ]),
      ],
    }),
  ],
};
