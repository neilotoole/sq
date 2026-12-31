import * as bootstrap from "bootstrap/dist/js/bootstrap.bundle.min.js";
// import 'bootstrap/dist/js/bootstrap.min.js'

// js.Build wraps Bootstrap as a module, so it doesn't set its usual global.
// gh-cards.js uses it.
window.bootstrap = bootstrap;
