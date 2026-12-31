// Terminal recordings (the asciicast shortcode). The player is large, so load it only when a recording is
// about to come into view.
const casts = document.querySelectorAll(".sq-cast");

if (casts.length) {
  const loadFile = (tag, attributes) =>
    new Promise((resolve, reject) => {
      const el = Object.assign(document.createElement(tag), attributes);
      el.onload = resolve;
      el.onerror = reject;
      document.head.append(el);
    });

  let loading = null;
  const loadPlayer = ({ player, playerCss }, font) => {
    loading ??= Promise.all([
      loadFile("script", { src: player }),
      loadFile("link", { rel: "stylesheet", href: playerCss }),
      // The player measures the font to size the terminal, so it needs the font first.
      document.fonts.load(font).catch(() => {}),
    ]);
    return loading;
  };

  const playsItself = (cast) =>
    JSON.parse(cast.dataset.options).autoPlay &&
    !window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  const start = async (cast) => {
    const style = getComputedStyle(cast);
    await loadPlayer(cast.dataset, `${style.fontSize} ${style.fontFamily}`);
    const options = { ...JSON.parse(cast.dataset.options), autoPlay: playsItself(cast) };
    cast.querySelector(".sq-cast-fallback")?.remove();
    const player = window.AsciinemaPlayer.create(cast.dataset.src, cast, {
      ...options,
      // The same type as a code block, whatever the recording's width.
      fit: false,
      terminalFontFamily: style.fontFamily,
      terminalFontSize: style.fontSize,
      terminalLineHeight: 1.6,
    });
    player.addEventListener("ready", () => {
      cast.querySelector(".ap-timer")?.setAttribute("aria-label", "Time");
    });
    if (options.autoPlay) {
      pauseOutOfView(cast, player);
    }
  };

  // A recording that plays by itself stops while less than half of it is in view. data-playing and the sq:cast
  // event tell the rest of the page, so that the home page's query (roll.js) can wait for it.
  const pauseOutOfView = (cast, player) => {
    let isWaiting = false;
    const report = (isPlaying) => {
      cast.toggleAttribute("data-playing", isPlaying);
      cast.dispatchEvent(new Event("sq:cast", { bubbles: true }));
    };
    player.addEventListener("play", () => report(true));
    player.addEventListener("pause", () => report(false));
    player.addEventListener("ended", () => report(false));
    new IntersectionObserver(
      ([{ isIntersecting }]) => {
        if (isIntersecting && isWaiting) {
          isWaiting = false;
          player.play();
        } else if (!isIntersecting && cast.hasAttribute("data-playing")) {
          isWaiting = true;
          player.pause();
        }
      },
      { threshold: 0.5 },
    ).observe(cast);
  };

  const whenInView = (list, options) => {
    const observer = new IntersectionObserver((entries) => {
      for (const { target, isIntersecting } of entries) {
        if (isIntersecting) {
          observer.unobserve(target);
          start(target).catch((err) => console.error("Can't show the recording:", err));
        }
      }
    }, options);
    for (const cast of list) {
      observer.observe(cast);
    }
  };
  whenInView([...casts].filter(playsItself), { threshold: 0.5 });
  whenInView(
    [...casts].filter((cast) => !playsItself(cast)),
    { rootMargin: "400px" },
  );
}
