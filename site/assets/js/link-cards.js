// Show a preview card for a link to a GitHub issue or PR, on hover or keyboard
// focus. The data comes from sq.io, not GitHub. If anything fails, there's no
// card, and the link works as usual.
//
// See also: /layouts/partials/footer/link-cards.html
//           https://github.com/neilotoole/link-hovercard
import { init } from "link-hovercard/core";

// The hourly data, then the copy saved when the site was built.
init({ sources: ["/link-hovercard/cards.json", "/link-hovercard-saved/cards.json"] });
