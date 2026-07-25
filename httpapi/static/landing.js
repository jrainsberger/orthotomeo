// The landing page's only script. It exists for one job: copy the three
// blocks a reader is meant to paste somewhere else - the sample prompt, the
// MCP server URL, and the config snippet.
//
// External rather than inline because the CSP allows no inline script, and
// that is worth keeping: app.js renders lexicon markup through innerHTML, so
// the absence of 'unsafe-inline' is load-bearing across the whole origin, not
// a detail of this page.
//
// Every button is next to the thing it copies and reads its text from the
// DOM, so there is one source of truth. That is why the config block is a
// <pre> with real newlines rather than <br> and &nbsp;: textContent does not
// turn <br> into a line break, so the old markup would have copied a
// single-line blob. The visible text and the copied text are the same string.
(function () {
  "use strict";

  var RESET_MS = 1800;

  function findSource(btn) {
    var wrap = btn.closest(".copy-wrap");
    return wrap ? wrap.querySelector("[data-copy-src]") : null;
  }

  // Collapse the runs of whitespace that indentation puts into the markup,
  // but only for prose. A <pre> is already exactly what it looks like.
  function textOf(el) {
    var raw = el.textContent || "";
    if (el.tagName === "PRE") return raw;
    return raw.replace(/\s+/g, " ").trim();
  }

  function setState(btn, message) {
    var label = btn.querySelector(".copy-label");
    if (!label) return;
    if (!btn.dataset.idleLabel) btn.dataset.idleLabel = label.textContent;
    label.textContent = message;
    window.clearTimeout(Number(btn.dataset.resetTimer));
    btn.dataset.resetTimer = String(
      window.setTimeout(function () {
        label.textContent = btn.dataset.idleLabel;
        btn.classList.remove("is-copied", "is-failed");
      }, RESET_MS)
    );
  }

  function copy(btn) {
    var src = findSource(btn);
    if (!src) return;
    var text = textOf(src);

    // navigator.clipboard needs a secure context. It is present on
    // https:// and on localhost, which covers the public site and local
    // development - but if it is missing, say so rather than appearing to
    // succeed. A copy button that silently does nothing is worse than none.
    if (!navigator.clipboard || !navigator.clipboard.writeText) {
      btn.classList.add("is-failed");
      setState(btn, "Select and copy");
      return;
    }
    navigator.clipboard.writeText(text).then(
      function () {
        btn.classList.add("is-copied");
        setState(btn, "Copied");
      },
      function () {
        btn.classList.add("is-failed");
        setState(btn, "Press Ctrl+C");
      }
    );
  }

  document.addEventListener("click", function (e) {
    var btn = e.target.closest("[data-copy]");
    if (btn) copy(btn);
  });
})();
