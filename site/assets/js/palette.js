// The search dialog (layouts/partials/theme/palette.html). With nothing typed, it shows all the docs, one
// group at a time. Otherwise it shows the sections that match.
const dialog = document.getElementById("sq-palette");

if (dialog !== null) {
  const input = dialog.querySelector("input");
  const groupList = dialog.querySelector(".sq-palette-groups");
  const list = dialog.querySelector(".sq-palette-list");
  const here = location.pathname.replace(/\/$/, "");

  const isMac = /Mac|iPhone|iPad/.test(navigator.platform);
  for (const key of document.querySelectorAll("[data-palette-key]")) {
    key.textContent = isMac ? "⌘K" : "Ctrl K";
  }

  let index = null;
  let group = 0;
  let selected = 0;

  function element(tag, className, text) {
    const el = document.createElement(tag);
    if (className) {
      el.className = className;
    }
    if (text) {
      el.textContent = text;
    }
    return el;
  }

  // Load the docs once, the first time that they're likely to be needed.
  let loading = null;
  function load() {
    loading ??= fetch(dialog.dataset.index)
      .then((res) => {
        if (!res.ok) {
          throw new Error(`${res.status} ${res.statusText}`);
        }
        return res.json();
      })
      .then((data) => {
        for (const { title, links } of data.groups) {
          for (const { url } of links) {
            const page = data.pages.find((p) => p.url === url);
            if (page) {
              page.group = title;
            }
          }
        }
        for (const page of data.pages) {
          page.titleLower = page.title.toLowerCase();
          page.textLower = page.text.toLowerCase();
          for (const section of page.sections) {
            section.titleLower = section.title.toLowerCase();
            section.textLower = section.text.toLowerCase();
          }
        }
        index = data;
        // Start at the group that the current page is in.
        group = Math.max(
          0,
          data.groups.findIndex(({ links }) => links.some(({ url }) => url === here)),
        );
      });
    return loading;
  }

  // How well a word matches some text: as all of it, at its start, at the start of a word, or anywhere.
  function wordScore(text, word) {
    const at = text.indexOf(word);
    if (at < 0) {
      return 0;
    }
    if (text === word) {
      return 5;
    }
    if (at === 0) {
      return 3;
    }
    return new RegExp(`(^|[^a-z0-9])${RegExp.escape?.(word) ?? word.replace(/\W/g, "\\$&")}`).test(
      text,
    )
      ? 2
      : 1;
  }

  // Every word has to be in the section, or in its page's title. A match in a title counts for most.
  function search(query) {
    const words = query.toLowerCase().split(/\s+/).filter(Boolean);
    const phrase = words.join(" ");
    const results = [];
    for (const page of index.pages) {
      const found = [];
      for (const section of page.sections) {
        const isTop = section.id === "";
        let score = 0;
        const all = words.every((word) => {
          // So that --insert finds the section named Insert.
          const name = word.replace(/^-+(?=.)/, "");
          const inPage = wordScore(page.titleLower, name) * (isTop ? 20 : 4);
          const inTitle = wordScore(section.titleLower, name) * 8;
          const inText =
            wordScore(section.textLower, word) + (isTop ? wordScore(page.textLower, word) * 3 : 0);
          score += inPage + inTitle + inText;
          return inPage + inTitle + inText > 0;
        });
        if (!all) {
          continue;
        }
        const title = isTop ? page.titleLower : section.titleLower;
        if (title === phrase || title === `sq ${phrase}`) {
          score += 80;
        } else if (
          words.length > 1 &&
          (title.includes(phrase) || section.textLower.includes(phrase))
        ) {
          score += 15;
        }
        found.push({ page, section, score });
      }
      // Up to three sections of a page, so that one long page doesn't fill the list.
      results.push(...found.sort((a, b) => b.score - a.score).slice(0, 3));
    }
    return { words, results: results.sort((a, b) => b.score - a.score).slice(0, 20) };
  }

  // Add text to an element, with the words that match marked.
  function appendMarked(el, text, words) {
    const pattern = words
      .toSorted((a, b) => b.length - a.length)
      .map((word) => word.replace(/[^\w\s]/g, "\\$&"))
      .join("|");
    for (const [i, part] of text.split(new RegExp(`(${pattern})`, "gi")).entries()) {
      el.append(i % 2 ? element("mark", "", part) : part);
    }
  }

  // The part of a section's text around the first match.
  function snippet(text, lower, words) {
    const at = Math.min(...words.map((word) => lower.indexOf(word)).filter((i) => i >= 0));
    if (!Number.isFinite(at)) {
      return text.slice(0, 160);
    }
    const start = at < 50 ? 0 : text.indexOf(" ", at - 50) + 1;
    return (start > 0 ? "… " : "") + text.slice(start, start + 160);
  }

  function option(url, i) {
    const a = element("a", "sq-palette-item");
    a.href = url;
    a.id = `sq-palette-${i}`;
    a.tabIndex = -1;
    a.setAttribute("role", "option");
    return a;
  }

  function select(i, scroll = true) {
    const items = [...list.querySelectorAll("a")];
    selected = items.length ? (i + items.length) % items.length : 0;
    for (const [n, item] of items.entries()) {
      item.setAttribute("aria-selected", n === selected);
    }
    if (items.length) {
      input.setAttribute("aria-activedescendant", items[selected].id);
      if (scroll) {
        items[selected].scrollIntoView({ block: "nearest" });
      }
    } else {
      input.removeAttribute("aria-activedescendant");
    }
  }

  function showGroups() {
    dialog.classList.remove("is-searching");
    groupList.replaceChildren(
      ...index.groups.map(({ title }, i) => {
        const tab = element("button", "", title);
        tab.type = "button";
        tab.tabIndex = -1;
        tab.setAttribute("role", "tab");
        tab.setAttribute("aria-selected", i === group);
        tab.addEventListener("click", () => {
          group = i;
          show();
          input.focus();
        });
        return tab;
      }),
    );
    groupList.children[group].scrollIntoView({ block: "nearest", inline: "nearest" });

    const { links } = index.groups[group];
    list.replaceChildren(
      ...links.map(({ name, url, text }, i) => {
        const a = option(url, i);
        a.append(element("strong", "", name));
        if (text) {
          a.append(element("span", "", text));
        }
        if (url === here) {
          a.setAttribute("aria-current", "page");
        }
        return a;
      }),
    );
    list.scrollTop = 0;
    select(
      Math.max(
        0,
        links.findIndex(({ url }) => url === here),
      ),
    );
  }

  function showResults(query) {
    dialog.classList.add("is-searching");
    const { words, results } = search(query);
    list.replaceChildren(
      ...results.map(({ page, section }, i) => {
        const a = option(section.id ? `${page.url}#${section.id}` : page.url, i);
        const title = element("strong");
        appendMarked(title, section.title || page.title, words);
        const where = section.title ? page.title : page.group;
        if (where) {
          title.append(element("small", "", where));
        }
        const text = element("span");
        // A page's description says more than the start of its text, unless the match is in the text.
        const useText = section.title || !words.every((word) => page.textLower.includes(word));
        appendMarked(
          text,
          (useText && snippet(section.text, section.textLower, words)) || page.text,
          words,
        );
        a.append(title, text);
        return a;
      }),
    );
    if (!results.length) {
      const none = element("p", "sq-palette-none", "Nothing in the docs matches ");
      none.append(element("strong", "", query), ".");
      list.append(none);
    }
    list.scrollTop = 0;
    select(0);
  }

  function show() {
    if (index === null) {
      return;
    }
    const query = input.value.trim();
    if (query) {
      showResults(query);
    } else {
      showGroups();
    }
  }

  function open() {
    if (dialog.open) {
      return;
    }
    dialog.showModal();
    input.select();
    load().then(show, (err) => {
      console.error("Can't load the search index:", err);
      loading = null;
      const failed = element("p", "sq-palette-none", "Search didn't load. ");
      const link = element("a", "", "Go to the docs");
      link.href = "/docs";
      failed.append(link, ".");
      list.replaceChildren(failed);
    });
  }

  for (const link of document.querySelectorAll("[data-palette]")) {
    link.setAttribute("aria-haspopup", "dialog");
    link.addEventListener("click", (event) => {
      if (!event.metaKey && !event.ctrlKey && !event.shiftKey) {
        event.preventDefault();
        open();
      }
    });
    link.addEventListener("pointerenter", () => load().catch(() => {}), { once: true });
  }

  document.addEventListener("keydown", (event) => {
    const isTyping = event.target.closest?.("input, textarea, select, [contenteditable]");
    if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
      event.preventDefault();
      if (dialog.open) {
        dialog.close();
      } else {
        open();
      }
    } else if (event.key === "/" && !isTyping && !event.metaKey && !event.altKey) {
      event.preventDefault();
      open();
    }
  });

  input.addEventListener("input", show);

  input.addEventListener("keydown", (event) => {
    const items = list.querySelectorAll("a");
    const isBrowsing = !dialog.classList.contains("is-searching");
    if (event.key === "ArrowDown") {
      select(selected + 1);
    } else if (event.key === "ArrowUp") {
      select(selected - 1);
    } else if (index && isBrowsing && (event.key === "ArrowRight" || event.key === "ArrowLeft")) {
      const { length } = index.groups;
      group = (group + (event.key === "ArrowRight" ? 1 : length - 1)) % length;
      show();
    } else if (event.key === "Enter" && !event.isComposing) {
      const item = items[selected];
      if (item && (event.metaKey || event.ctrlKey)) {
        window.open(item.href);
      } else {
        item?.click();
      }
    } else {
      return;
    }
    event.preventDefault();
  });

  // Follow the pointer only when it moves, not when the list scrolls under it.
  list.addEventListener("pointermove", (event) => {
    const item = event.target.closest("a.sq-palette-item");
    if (item && item.getAttribute("aria-selected") !== "true") {
      select([...list.querySelectorAll("a")].indexOf(item), false);
    }
  });

  // A link to a section of this page doesn't load a page, so close the dialog here.
  list.addEventListener("click", (event) => {
    if (event.target.closest("a") && !event.metaKey && !event.ctrlKey) {
      dialog.close();
    }
  });

  dialog.querySelector(".sq-palette-close").addEventListener("click", () => dialog.close());

  // The backdrop is part of the dialog element, but outside its box.
  dialog.addEventListener("click", (event) => {
    if (event.target === dialog) {
      dialog.close();
    }
  });
}
