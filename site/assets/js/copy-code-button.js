// Add a Copy button to each highlighted code block. It copies the code element's data-copy attribute if
// it has one, and otherwise the text of the block.
//
// See also: /assets/css/theme/50-code.css
//           /layouts/_default/_markup/render-codeblock-shell.html
function createCopyButton(highlightDiv) {
  const chromaDiv = highlightDiv.querySelector("pre.chroma");
  if (!chromaDiv) {
    return;
  }

  const button = document.createElement("button");
  button.className = "btn btn-copy";
  button.type = "button";
  button.dataset.label = copyLabel(chromaDiv.querySelector("code"));
  // On a touch screen, the button shows an icon instead of the label.
  button.setAttribute("aria-label", button.dataset.label);
  button.addEventListener("click", () => copyCodeToClipboard(button, highlightDiv));

  chromaDiv.insertBefore(button, chromaDiv.firstChild);
}

document.querySelectorAll(".highlight").forEach((highlightDiv) => {
  createCopyButton(highlightDiv);
});

// Say what the button copies. render-codeblock-shell.html sets data-copy on a block
// that has commands, and gives each command one .gp prompt.
function copyLabel(code) {
  if (!code?.dataset.copy) {
    return "Copy";
  }
  return code.querySelectorAll(".gp").length > 1 ? "Copy commands" : "Copy command";
}

// Each button's timer for removing its "Copied" label.
const copiedTimers = new WeakMap();

async function copyCodeToClipboard(button, highlightDiv) {
  // render-codeblock-shell.html sets data-copy to a block's commands, without
  // their output. Copy all of any other block.
  const code = highlightDiv.querySelector(".chroma > code");
  const codeToCopy = code.dataset.copy || code.textContent;
  let copied = true;
  try {
    // Don't check navigator.permissions first: Safari doesn't support
    // "clipboard-write" there, and throws an error.
    await navigator.clipboard.writeText(codeToCopy);
  } catch (_) {
    // For example, navigator.clipboard is undefined if the page isn't served
    // over HTTPS or from localhost.
    copied = copyCodeBlockExecCommand(codeToCopy, highlightDiv);
  }

  if (copied) {
    button.classList.add("copied");
    button.setAttribute("aria-label", "Copied");
    clearTimeout(copiedTimers.get(button));
    copiedTimers.set(
      button,
      setTimeout(() => {
        button.classList.remove("copied");
        button.setAttribute("aria-label", button.dataset.label);
      }, 1500),
    );
  }
}

function copyCodeBlockExecCommand(codeToCopy, highlightDiv) {
  // Focus moves to the text area to copy, so put it back afterward.
  const focused = document.activeElement;
  const textArea = document.createElement("textarea");
  textArea.className = "copyable-text-area";
  textArea.value = codeToCopy;
  highlightDiv.insertBefore(textArea, highlightDiv.firstChild);
  try {
    textArea.focus({ preventScroll: true });
    textArea.select();
    return document.execCommand("copy");
  } catch (_) {
    return false;
  } finally {
    highlightDiv.removeChild(textArea);
    focused?.focus({ preventScroll: true });
  }
}
