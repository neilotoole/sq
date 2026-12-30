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

  const start = async (cast) => {
    const style = getComputedStyle(cast);
    await loadPlayer(cast.dataset, `${style.fontSize} ${style.fontFamily}`);
    const options = JSON.parse(cast.dataset.options);
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
      options.autoPlay = false;
    }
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
  };

  const observer = new IntersectionObserver(
    (entries) => {
      for (const { target, isIntersecting } of entries) {
        if (isIntersecting) {
          observer.unobserve(target);
          start(target).catch((err) => console.error("Can't show the recording:", err));
        }
      }
    },
    { rootMargin: "400px" },
  );
  for (const cast of casts) {
    observer.observe(cast);
  }
}
