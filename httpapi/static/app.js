// orthotomeo web UI - plain fetch + DOM, no framework (T27 decision).

// Must match the #corpus <select>'s <option> values in index.html exactly -
// these are the only corpora /interlinear and /concord accept
// (retriever.IsWordCorpus server-side). KJV/ASV/WEB/Brenton are verse-text
// editions, not word-tagged corpora, and a Citation from /verse or /passage
// carries one of those as its `edition` - refCell must not build an
// interlinear cross-link from one (found in real use: clicking a KJV
// citation's ref set the corpus <select> to "KJV", an option that doesn't
// exist, leaving it unselected and blank - the request then failed with
// "missing required query param \"corpus\"").
const WORD_CORPORA = new Set(["TAGNT", "TAHOT", "Swete", "OSS-LXX-lemma"]);

const MODES = {
  // One Read mode replaces the old Verse and Passage pills. A verse is a
  // passage of length one, so the two modes were asking the same question
  // with different field names - and once both had defaults they returned
  // byte-identical results, which is how it was noticed.
  //
  // The range end is optional: blank reads one verse. Which endpoint that
  // means is the client's business, not the reader's, so this mode carries
  // a request() instead of a fixed endpoint. Both endpoints are unchanged.
  //
  // /verse and /passage take different parameter NAMES for the same idea
  // (chapter/verse vs start_chapter/start_verse), which is exactly the
  // seam a reader should never have to see.
  read: {
    endpoint: "/verse", // the no-range case; request() overrides for a range
    fields: ["book", "chapter", "verse", "end_chapter", "end_verse", "editions"],
    request(params) {
      const endCh = params.get("end_chapter");
      const endVs = params.get("end_verse");
      if (!endCh && !endVs) {
        // A single verse. /verse also reports prev_ref/next_ref, so
        // reading one verse keeps its navigation.
        params.delete("end_chapter");
        params.delete("end_verse");
        return { url: "/verse", params, navigable: true };
      }
      // A range. Either end field alone is enough - the missing half
      // defaults to the start, so "through verse 5" means what it looks
      // like without also retyping the chapter.
      const p = new URLSearchParams();
      p.set("book", params.get("book") || "");
      p.set("start_chapter", params.get("chapter") || "");
      p.set("start_verse", params.get("verse") || "");
      p.set("end_chapter", endCh || params.get("chapter") || "");
      p.set("end_verse", endVs || params.get("verse") || "");
      if (params.get("editions")) p.set("editions", params.get("editions"));
      return { url: "/passage", params: p, navigable: false };
    },
  },
  concord: {
    endpoint: "/concord",
    // "countfirst" is a button, not a query param: it is listed so the
    // field-visibility machinery shows it on this mode only. gatherParams
    // skips it because the field holds no named input.
    fields: ["query", "corpus", "by", "phrase", "window", "countfirst"],
  },
  // One Interlinear mode over /interlinear (T48). It replaced three pills -
  // parse, attest and interlinear - that asked the same question three times:
  // /attest was a strict subset of /parse, and /interlinear carried
  // everything /parse did except attestation, which T48 added to it. So
  // /interlinear is now the complete word row and one request answers what
  // used to take three modes.
  //
  // The endpoints themselves are untouched and still separately documented:
  // an MCP client that wants attestation alone should not have to pull
  // grammar and gloss it will discard. This collapse is the UI's.
  interlinear: {
    endpoint: "/interlinear",
    fields: ["book", "chapter", "verse", "word", "corpus"],
  },
  define: {
    endpoint: "/define",
    fields: ["dstrong"],
  },
};

const modeSelect = document.getElementById("mode");
const statusEl = document.getElementById("status");
const resultsEl = document.getElementById("results");
const sourcesEl = document.getElementById("sources");
const backLinkEl = document.getElementById("backLink");

// --- book autocomplete ---------------------------------------------------
//
// The book field stays a free-text input (not a <select>) - this is a
// single fluent user's tool, and forcing a dropdown would slow down typing
// a code someone already knows. A <datalist> adds suggestions and
// typo-catching without giving up that speed; unlike a <select> it doesn't
// strictly enforce a valid choice, which is the accepted trade-off.
// Populated from the real canonical registry (GET /books, backed by the
// same books.json every loader treats as ground truth) rather than a
// hand-typed <option> list in index.html, so it can't drift from the real
// 66-book list.
fetch("/books")
  .then((res) => res.json())
  .then((list) => {
    const datalist = document.getElementById("books");
    for (const b of list) {
      datalist.appendChild(el("option", { value: b.code, text: `${b.code} — ${b.name}` }));
    }
  })
  .catch(() => {
    /* autocomplete is a nice-to-have; a failed fetch just leaves the field
       as a plain text input, still fully usable. */
  });

// --- form <-> params -------------------------------------------------

// fieldValue reads one named field regardless of its control type -
// checkboxes (editions: several boxes sharing one name, gather every
// CHECKED one - a plain click on a native <select multiple> silently
// deselects everything else, which is why this isn't a multi-select) or a
// plain input/select.
function fieldValue(mode, name) {
  const checkboxes = document.querySelectorAll(`[data-field="${name}"] input[type="checkbox"][name="${name}"]`);
  if (checkboxes.length > 0) {
    return Array.from(checkboxes)
      .filter((c) => c.checked)
      .map((c) => c.value)
      .join(",");
  }
  const input = document.querySelector(`[data-field="${name}"] [name="${name}"]`);
  return input ? input.value : "";
}

// setFieldValue is fieldValue's inverse - used both to pre-fill a
// cross-link's target field and to restore a field when navigating back.
function setFieldValue(name, value) {
  const checkboxes = document.querySelectorAll(`[data-field="${name}"] input[type="checkbox"][name="${name}"]`);
  if (checkboxes.length > 0) {
    const values = new Set(value ? value.split(",") : []);
    for (const c of checkboxes) c.checked = values.has(c.value);
    return;
  }
  const input = document.querySelector(`[data-field="${name}"] [name="${name}"]`);
  if (input) input.value = value || "";
}

function gatherParams(mode) {
  const params = new URLSearchParams();
  for (const name of MODES[mode].fields) {
    const v = fieldValue(mode, name);
    if (v !== "") params.set(name, v);
  }
  return params;
}

function applyParams(mode, params) {
  for (const name of MODES[mode].fields) {
    setFieldValue(name, params.get(name) || "");
  }
}

// --- search + history --------------------------------------------------
//
// The URL is the state (T54). Before this the app never touched location,
// so the browser had no record that anything had happened: Back left the
// app entirely, refresh reset to defaults, and no result could be shared.
//
// There was also a private historyStack driving a "‹ back" link, which
// tracked only cross-link jumps. That was the real defect - two history
// models that disagreed about what "back" meant, one of them invisible to
// the button every reader reaches for first. It is gone; the affordance
// remains and delegates to the browser.
//
// State lives in the query string rather than a hash: /app/ is served
// regardless of query, so nothing on the server changes, and the URL is
// shareable. Every search pushes an entry, including a prev/next step -
// Back undoing a Next is what a reader expects, and the cost (reading
// twenty verses means twenty entries) is the honest trade.

// urlFor renders a mode plus its form state as the address that would
// reproduce it.
function urlFor(mode) {
  const params = gatherParams(mode);
  params.set("mode", mode);
  return `${window.location.pathname}?${params.toString()}`;
}

// depth is how many entries deep into THIS app the reader is. Every state
// carries its own, because window.history.length counts the whole browsing
// session - it is already 2 on arrival from the landing page, so it cannot
// answer "is there an in-app result behind me".
//
// depth 0 is the unsubmitted form. It is a real state worth recording: Back
// from a first search should land on the empty form, not on a stateless
// entry that leaves stale results on screen while the URL says otherwise.
let depth = 0;

// recordState puts the current mode and form state in the address bar.
function recordState(mode, replace, ran) {
  if (!replace) depth += 1;
  const state = { mode, params: gatherParams(mode).toString(), depth, ran };
  const url = ran ? urlFor(mode) : window.location.pathname;
  if (replace) window.history.replaceState(state, "", url);
  else window.history.pushState(state, "", url);
  updateBackLink();
}

// updateBackLink shows the affordance only when there is an in-app entry
// behind the reader. At depth 0 the previous entry belongs to whatever site
// they came from, and offering "back" for that would be a lie about what
// the link does.
function updateBackLink() {
  // The `hidden` attribute rather than an inline display style: the markup
  // starts hidden without a style="" attribute, which keeps the page clean
  // under a CSP with no 'unsafe-inline' for styles.
  backLinkEl.hidden = depth === 0;
}

// restore applies a recorded state to the form and re-runs it. Re-fetching
// rather than caching rendered markup keeps one source of truth for what a
// result looks like; results are small and Back is infrequent.
//
// A state with ran=false is the pristine form: restore the fields and clear
// the results rather than firing a search nobody asked for.
function restore(state) {
  if (!state || !MODES[state.mode]) return false;
  depth = state.depth || 0;
  modeSelect.value = state.mode;
  showFieldsFor(state.mode);
  syncPills(state.mode);
  applyParams(state.mode, new URLSearchParams(state.params || ""));
  if (state.ran === false) {
    statusEl.textContent = "";
    statusEl.classList.remove("error");
    resultsEl.innerHTML = "";
    sourcesEl.innerHTML = "";
    hideTooltip();
    updateBackLink();
    return true;
  }
  runSearch(state.mode, { record: false });
  return true;
}

window.addEventListener("popstate", (ev) => {
  if (ev.state && restore(ev.state)) return;
  // No usable state on the entry (an old one, or one this app did not
  // create): fall back to the address bar, which holds the same information
  // in its shareable form.
  if (!restore(stateFromLocation())) depth = 0;
  updateBackLink();
});

// stateFromLocation reads the address bar, which is how a deep link, a
// refresh, and a pasted URL all enter the app. Depth 0 because arriving by
// URL means there is nothing of ours behind you, however you got here.
function stateFromLocation() {
  const params = new URLSearchParams(window.location.search);
  const mode = params.get("mode");
  if (!mode || !MODES[mode]) return null;
  params.delete("mode");
  return { mode, params: params.toString(), depth: 0, ran: true };
}

// buildRequest resolves a mode to the URL and params it should actually
// send. Most modes are a fixed endpoint; a mode with a request() picks
// based on what the reader filled in (see read). navigable says whether
// prev/next applies at all - a range has no single "next verse", so the
// nav bar is not merely empty there, it is inapplicable.
function buildRequest(mode) {
  const params = gatherParams(mode);
  const spec = MODES[mode];
  if (spec.request) return spec.request(params);
  return { url: spec.endpoint, params, navigable: mode === "interlinear" };
}

// runSearch fetches and renders. opts.record=false is used when the search
// is itself the result of a history navigation - recording then would push
// the entry the reader just moved off, and Back would never escape.
async function runSearch(mode, opts) {
  const record = !opts || opts.record !== false;
  const req = buildRequest(mode);
  if (record) recordState(mode, false, true);
  statusEl.textContent = "loading...";
  statusEl.classList.remove("error");
  resultsEl.innerHTML = "";
  sourcesEl.innerHTML = "";
  hideTooltip();

  try {
    const res = await fetch(`${req.url}?${req.params.toString()}`);
    const body = await res.json();
    if (!res.ok) {
      // An over-cap refusal is not a failure, it is the engine keeping its
      // promise: complete-or-fail taking its fail branch rather than handing
      // back a truncated list. It carries structured counts, so it gets its
      // own panel instead of the generic error style.
      if (typeof body.matched === "number" && typeof body.limit === "number") {
        statusEl.textContent = "";
        renderOverCap(mode, body);
        return;
      }
      statusEl.textContent = body.error || `request failed (${res.status})`;
      statusEl.classList.add("error");
      return;
    }
    statusEl.textContent = "";
    render(mode, body, req);
  } catch (err) {
    statusEl.textContent = String(err);
    statusEl.classList.add("error");
  }
}

// crossLinkTo jumps to another mode with specific field values pre-filled
// (e.g. a lemma cell -> concord mode, query=that lemma) and runs the
// search immediately - the whole point is landing on the answer, not a
// pre-filled form waiting for another click. runSearch records the new
// state, so the browser's Back undoes the jump - there is no separate
// stack to keep in step.
function crossLinkTo(mode, fieldValues) {
  modeSelect.value = mode;
  showFieldsFor(mode);
  syncPills(mode);
  for (const [name, value] of Object.entries(fieldValues)) {
    setFieldValue(name, value);
  }
  runSearch(mode);
}

// The visible affordance and the browser button are now the same action,
// so a reader cannot get two different results depending on which they
// reach for.
backLinkEl.addEventListener("click", (ev) => {
  ev.preventDefault();
  window.history.back();
});

function showFieldsFor(mode) {
  for (const el of document.querySelectorAll(".field")) {
    el.classList.toggle("active", MODES[mode].fields.includes(el.dataset.field));
  }
}

// The pill nav is the visible mode control; the (visually hidden) <select>
// stays the single source of truth. Pills write to it and dispatch "change",
// so field visibility has exactly one owner no matter which control moved -
// including crossLinkTo(), which sets modeSelect.value directly and would
// otherwise leave the pills lying about the current mode.
const modePills = document.getElementById("modePills");

function syncPills(mode) {
  if (!modePills) return;
  for (const pill of modePills.querySelectorAll("[data-mode]")) {
    const on = pill.dataset.mode === mode;
    // aria-current carries the state for assistive tech AND drives the
    // active styling, so the two can never disagree.
    if (on) pill.setAttribute("aria-current", "true");
    else pill.removeAttribute("aria-current");
  }
}

if (modePills) {
  modePills.addEventListener("click", (ev) => {
    const pill = ev.target.closest("[data-mode]");
    if (!pill) return;
    modeSelect.value = pill.dataset.mode;
    modeSelect.dispatchEvent(new Event("change"));
  });
}

modeSelect.addEventListener("change", () => {
  showFieldsFor(modeSelect.value);
  syncPills(modeSelect.value);
});

// --- first paint ---------------------------------------------------------
//
// A deep link, a refresh and a pasted URL all arrive the same way: as query
// params. If they name a mode, adopt them and run; otherwise leave the T49
// defaults sitting in an unsubmitted form.
//
// Either way the entry is REPLACED rather than pushed, so the reader's
// first Back leaves the app (to the landing page they came from) instead
// of stepping onto a duplicate of where they already are.
const initial = stateFromLocation();
if (initial) {
  // A deep link, a refresh, or a pasted URL: adopt it and run it.
  //
  // Deferred to after the document finishes parsing rather than fired
  // inline. A fetch issued mid-parse is fragile - observed hanging in a
  // real browser while the identical request one tick later returned
  // immediately - and there is nothing to gain from racing the parser for
  // a request whose result renders into elements further down the page.
  window.history.replaceState(initial, "", window.location.href);
  window.addEventListener("DOMContentLoaded", () => restore(initial));
} else {
  // A cold arrival. Record the pristine form so Back from the first search
  // returns here rather than to a stateless entry.
  showFieldsFor(modeSelect.value);
  syncPills(modeSelect.value);
  recordState(modeSelect.value, true, false);
}

document.getElementById("search").addEventListener("submit", (ev) => {
  ev.preventDefault();
  runSearch(modeSelect.value);
});

// --- verse-by-verse navigation (T50) -------------------------------------
//
// The engine reports the neighbouring references on the response, so this
// does no arithmetic: it renders whatever came back. An absent prev_ref or
// next_ref means there is genuinely nothing there - the end of the spine,
// or the edge of what this corpus carries - and the button says so rather
// than disappearing, because a control that vanishes leaves a reader
// wondering whether it failed.
function renderNav(mode, body) {
  // No early return when both neighbours are absent. That case is real -
  // a corpus with one word-bearing verse is genuinely both its own start
  // and its own end - and hiding the bar there would be the one moment a
  // reader most needs to be told why they cannot move.
  //
  // Read the corpus only in modes that actually use it: the <select> keeps
  // a value while hidden, so asking unconditionally made Verse mode claim
  // "start of the corpus in TAGNT" for a KJV lookup.
  const corpus = MODES[mode].fields.includes("corpus") ? fieldValue(mode, "corpus") : "";
  const label = (r) => `${r.book} ${r.chapter}:${r.verse}`;
  const go = (r) => {
    setFieldValue("book", r.book);
    setFieldValue("chapter", String(r.chapter));
    setFieldValue("verse", String(r.verse));
    runSearch(mode);
  };

  const button = (r, back, atEndText) => {
    if (!r) {
      // Stated, not hidden. In Word mode the reason is the corpus, which
      // is a fact worth naming - TAGNT ending at Revelation is not a bug.
      const why = corpus ? `${atEndText} in ${corpus}` : atEndText;
      return el("span", { class: "nav-end", text: why });
    }
    const b = el("button", {
      type: "button",
      class: "btn-secondary nav-btn",
      text: back ? `‹ ${label(r)}` : `${label(r)} ›`,
    });
    b.addEventListener("click", () => go(r));
    return b;
  };

  resultsEl.appendChild(
    el("nav", { class: "vnav", "aria-label": "verse navigation" }, [
      button(body.prev_ref, true, "start of the corpus"),
      button(body.next_ref, false, "end of the corpus"),
    ])
  );
}

function render(mode, body, req) {
  if (mode === "define") {
    renderEntry(body);
    return;
  }
  if (mode === "interlinear") {
    renderSummary(mode, (body.words || []).length, body);
    renderWords(body.words || []);
    renderNav(mode, body);
    renderSources(body.sources || {});
    return;
  }
  renderSummary(mode, (body.citations || []).length, body);
  renderCitations(body.citations || [], body.sources || {});
  // Nav is gated on applicability, not on whether neighbours came back:
  // a range has no single "next verse", so the bar is absent rather
  // than showing two edge messages.
  if (req && req.navigable) renderNav(mode, body);
  renderSources(body.sources || {});
}

// renderSummary states what was asked and what came back. The count is the
// point: without it the engine never actually asserts "this is all of them",
// and complete-or-fail is a claim on the About page rather than something a
// reader sees hold. The flagged tally is here for the same reason - an
// exception should be announced, not left to be spotted.
function renderSummary(mode, n, body) {
  const rows = body.citations || body.words || [];
  const flagged = rows.filter((r) => r.confidence && r.confidence !== "High").length;
  const noun = mode === "interlinear" ? "words" : mode === "read" ? "citations" : "matches";

  const bar = el("div", { class: "result-bar" }, [
    el("div", { class: "result-what", text: describeQuery(mode) }),
  ]);
  const badge = el("div", { class: n === 0 ? "cof cof-empty" : "cof" }, [
    document.createTextNode(n === 0 ? "no matches - complete" : `${n} ${noun} · complete`),
  ]);
  bar.appendChild(badge);
  if (flagged > 0) {
    bar.appendChild(el("div", { class: "cof cof-flagged", text: `${flagged} flagged` }));
  }
  // Say the sort order rather than leaving a reader to infer it from the
  // first few rows (T47 - a user asked, and at the time the honest answer
  // was that there wasn't one). Concordance only: it is the mode that spans
  // books, so it is the only one where the ordering is a real question.
  if (n > 1 && mode === "concord") {
    bar.appendChild(el("div", { class: "result-order", text: "canonical order" }));
  }
  resultsEl.appendChild(bar);

  // Stated once so the two values are readable without hovering: what High
  // asserts, and what a Flagged row is telling you to go check.
  if (n > 0) {
    resultsEl.appendChild(
      el("div", { class: "legend" }, [
        el("span", { text: "confidence:" }),
        el("span", { class: "badge high", text: "High" }),
        el("span", { text: "exact from the corpus" }),
        el("span", { class: "badge flagged", text: "Flagged" }),
        el("span", { text: "reached by alignment, or a gap - always carries a note" }),
      ])
    );
  }
}

// describeQuery echoes the query back in the result bar, so a printed or
// pasted result still says what was asked.
function describeQuery(mode) {
  const v = (name) => {
    const input = document.querySelector(`[data-field="${name}"] [name="${name}"]`);
    return input && input.value ? input.value.trim() : "";
  };
  const parts = [];
  if (v("book")) {
    let ref = v("book").toUpperCase();
    if (v("chapter")) ref += ` ${v("chapter")}`;
    if (v("verse")) ref += `:${v("verse")}`;
    // Echo the range when there is one, so a printed or pasted result says
    // it read MAT 1:1-1:5 rather than just MAT 1:1.
    if (v("end_chapter") || v("end_verse")) {
      const endCh = v("end_chapter") || v("chapter");
      const endVs = v("end_verse") || v("verse");
      ref += endCh && endCh !== v("chapter") ? `-${endCh}:${endVs}` : `-${endVs}`;
    }
    parts.push(ref);
  }
  if (v("query")) parts.push(v("query"));
  if (v("phrase")) parts.push(v("phrase"));
  if (v("dstrong")) parts.push(v("dstrong"));
  parts.push(mode);
  if (v("corpus") && mode !== "read") parts.push(v("corpus"));
  return parts.filter(Boolean).join(" · ");
}

// renderOverCap is the refusal, shown as the engine doing its job. It leads
// with the real count, says why a partial answer was not returned, and points
// at Count - which is never capped, because it returns numbers rather than
// citations.
async function renderOverCap(mode, body) {
  const bar = el("div", { class: "result-bar" }, [
    el("div", { class: "result-what", text: describeQuery(mode) }),
    el("div", { class: "cof cof-refused", text: "refused · over cap" }),
  ]);
  resultsEl.appendChild(bar);

  const panel = el("div", { class: "overcap" }, [
    el("div", { class: "overcap-head" }, [
      el("div", { class: "overcap-n", text: body.matched.toLocaleString() }),
      el("div", { class: "overcap-lab", text: "occurrences match" }),
    ]),
    el("p", { class: "overcap-body" }, [
      document.createTextNode(
        `That is more than this instance returns in one result (limit ${body.limit.toLocaleString()}). ` +
          "Complete-or-fail means the engine will not hand back a partial or sampled list, so it refuses the query " +
          "rather than quietly truncating it. Narrow it with a phrase or a more specific lemma - or ask for the count, " +
          "which is never capped, because it returns numbers rather than citations."
      ),
    ]),
  ]);
  resultsEl.appendChild(panel);

  // The tally is the answer to the query that could not be returned, so it
  // is fetched right here rather than left as a suggestion. count is never
  // capped, which is the whole reason it can answer this.
  const tally = await fetchCount(
    fieldValue(mode, "query"),
    fieldValue(mode, "corpus"),
    fieldValue(mode, "by")
  );
  if (tally && tally.by_book) {
    const bars = byBookBars(tally.by_book, 8);
    if (bars) panel.appendChild(bars);
  }
}


// byBookBars renders a tally as a ranked bar list. The shape of the evidence
// is itself information - "mostly Acts" is a different fact from "spread
// evenly" - and it is the thing a bare total cannot say.
function byBookBars(byBook, topN) {
  const entries = Object.entries(byBook || {}).sort((a, b) => b[1] - a[1]);
  if (entries.length === 0) return null;
  const shown = topN ? entries.slice(0, topN) : entries;
  const max = shown[0][1];
  const total = entries.reduce((sum, e) => sum + e[1], 0);

  const wrap = el("div", { class: "bybook" }, [
    el("div", { class: "rail-label", text: topN && entries.length > topN
      ? `By book (top ${shown.length} of ${entries.length})`
      : "By book" }),
  ]);
  for (const [book, n] of shown) {
    // The width is set through the CSSOM rather than a style="" attribute:
    // the CSP has no 'unsafe-inline' for styles, and a property assignment
    // is not an inline style.
    const fill = el("span", { class: "bb-fill" });
    fill.style.width = `${Math.round((n / max) * 100)}%`;
    wrap.appendChild(
      el("div", { class: "bb" }, [
        el("span", { class: "bb-book", text: book }),
        el("span", { class: "bb-track" }, [fill]),
        el("span", { class: "bb-n", text: n.toLocaleString() }),
      ])
    );
  }
  if (topN && entries.length > topN) {
    wrap.appendChild(
      el("div", { class: "bb-more", text: `+ ${entries.length - shown.length} more books · ${total.toLocaleString()} total` })
    );
  }
  return wrap;
}

// fetchVerseText pulls one edition's rendering of a reference. Failure is
// silent: it decorates the reading panel and is never the result itself.
async function fetchVerseText(ref, edition) {
  try {
    const p = new URLSearchParams({
      book: ref.book,
      chapter: String(ref.chapter),
      verse: String(ref.verse),
      editions: edition,
    });
    const res = await fetch(`/verse?${p.toString()}`);
    if (!res.ok) return null;
    const body = await res.json();
    const hit = (body.citations || []).find((c) => c.text);
    return hit ? hit.text : null;
  } catch {
    return null;
  }
}

// fetchCount asks the tally endpoint, which is never capped because it
// returns numbers rather than citations. Failure is silent by design: the
// count enriches a view, it is never the view.
async function fetchCount(query, corpus, by) {
  try {
    const p = new URLSearchParams({ query, corpus });
    if (by) p.set("by", by);
    const res = await fetch(`/count?${p.toString()}`);
    if (!res.ok) return null;
    return await res.json();
  } catch {
    return null;
  }
}

function el(tag, attrs, children) {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k === "text") n.textContent = v;
    else if (k === "html") n.innerHTML = v;
    else n.setAttribute(k, v);
  }
  for (const c of children || []) n.appendChild(c);
  return n;
}

// xlink is a cross-link cell: styled and keyboard-focusable like a real
// link (not a div with an onclick - tab order and Enter-to-activate come
// free), navigating to another mode with context carried over instead of
// requiring the reader to retype what they're already looking at.
function xlink(text, onActivate) {
  const a = el("a", { href: "#", class: "xlink", text });
  a.addEventListener("click", (ev) => {
    ev.preventDefault();
    onActivate();
  });
  return a;
}

function confidenceBadge(confidence, caveat) {
  const cls = confidence === "High" ? "high" : "flagged";
  const title =
    confidence === "High"
      ? "High confidence: a direct, unambiguous match - no alignment guesswork involved."
      : caveat || "Flagged: this result involved an inexact alignment or a gap in the source data - see the note below it.";
  return el("span", { class: `badge ${cls}`, text: confidence, title });
}

// ATTESTATION_TITLE gives a plain-language gloss for the Type letters
// (N=Nestle-Aland, K=KJV-source/Scrivener, O=other editions) so "KO" isn't
// opaque shorthand with no explanation anywhere in the UI.
function attestationTitle(attestation) {
  if (!attestation) return "";
  const known = { N: "Nestle-Aland", K: "KJV-source (Scrivener)", O: "other editions" };
  const letters = attestation.replace(/[()]/g, "").split("");
  const parts = letters.map((l) => known[l.toUpperCase()] || l);
  return `Type ${attestation}: attested in ${parts.join(", ")}.`;
}

// superscriptNumber renders a row index as a footnote-style ordinal mark
// (¹, ², ..., ¹⁰, ...) - the citation number IS a footnote reference in a
// critical edition, not a generic "row 1, row 2" index, so it's styled and
// spelled that way rather than as a plain digit in its own column.
const SUPERSCRIPT_DIGITS = { 0: "⁰", 1: "¹", 2: "²", 3: "³", 4: "⁴", 5: "⁵", 6: "⁶", 7: "⁷", 8: "⁸", 9: "⁹" };
function superscriptNumber(n) {
  return String(n)
    .split("")
    .map((d) => SUPERSCRIPT_DIGITS[d] ?? d)
    .join("");
}
function ordinalCell(n) {
  return el("td", { class: "ordinal", "aria-label": `row ${n}`, text: superscriptNumber(n) });
}

function origCell(text, translit) {
  // dir="auto" (not a hardcoded "rtl") lets the browser's own bidi
  // algorithm pick direction per cell, since the same column holds LTR
  // Greek and RTL Hebrew depending on corpus - this is the one piece of
  // the whole UI that requires zero special-casing to render either
  // correctly, the reason a browser beats a native GUI toolkit here.
  const td = el("td", { class: "orig", dir: "auto" }, [
    el("div", { class: "orig-text", text: text || "" }),
  ]);
  if (translit) td.appendChild(el("div", { class: "translit", text: translit }));
  return td;
}

function refCell(ref, corpus) {
  const text = `${ref.book}.${ref.chapter}.${ref.verse}`;
  if (!corpus || !WORD_CORPORA.has(corpus)) return el("td", { text });
  return el("td", {}, [
    xlink(text, () => crossLinkTo("interlinear", { book: ref.book, chapter: String(ref.chapter), verse: String(ref.verse), corpus })),
  ]);
}

function lemmaCell(lemma, corpus) {
  if (!lemma) return el("td", {});
  if (!corpus) return el("td", { dir: "auto", text: lemma });
  return el("td", { dir: "auto" }, [xlink(lemma, () => crossLinkTo("concord", { query: lemma, corpus, by: "lemma" }))]);
}

// attestationCell is the T48 witnesses badge: the Type code (NKO, KO, ...)
// visible on every word row, with the manuscript list one hover or one
// keypress away rather than filling a column nobody scans.
//
// Why it is visible by default at all: a word every witness carries and a
// word that divides between the critical and Byzantine editions must be
// distinguishable at a glance. Surfacing that divergence is the point -
// hiding it behind a click would smooth over exactly what the corpus was
// built to keep.
//
// Accessibility: the code is never the only carrier of meaning. It is
// focusable, it has an aria-label spelling out the editions in words, and
// nothing here is encoded in colour. Focus reveals the same tooltip hover
// does, so it is reachable without a mouse.
function attestationCell(attestation, manuscripts) {
  const td = el("td", { class: "attest-cell" });
  if (!attestation) return td;

  const detail = [attestationTitle(attestation), manuscripts && `Editions: ${manuscripts}`]
    .filter(Boolean)
    .join(" ");
  const badge = el("span", {
    class: "badge attest",
    text: attestation,
    tabindex: "0",
    role: "note",
    "aria-label": detail || attestation,
  });
  badge.addEventListener("mouseenter", () => showStaticTooltip(badge, detail));
  badge.addEventListener("focus", () => showStaticTooltip(badge, detail));
  badge.addEventListener("mouseleave", hideTooltip);
  badge.addEventListener("blur", hideTooltip);
  // Touch has no hover and no focus-on-tap for a span: make a tap toggle it.
  badge.addEventListener("click", () => {
    if (tooltipEl && tooltipEl.style.display === "block") hideTooltip();
    else showStaticTooltip(badge, detail);
  });
  td.appendChild(badge);
  return td;
}

function dstrongCell(dstrong) {
  if (!dstrong) return el("td", {});
  const a = xlink(dstrong, () => {
    hideTooltip();
    crossLinkTo("define", { dstrong });
  });
  a.addEventListener("mouseenter", () => scheduleGlossPreview(a, dstrong));
  a.addEventListener("focus", () => scheduleGlossPreview(a, dstrong));
  a.addEventListener("mouseleave", cancelGlossPreview);
  a.addEventListener("blur", cancelGlossPreview);
  return el("td", {}, [a]);
}

// --- hover gloss preview -------------------------------------------------
//
// A dStrong link's click-through (define mode) already shows the full
// gloss/definition/translit - the preview is a lighter-weight "what does
// this mean" for someone skimming many rows without leaving the results,
// not a replacement for the full view. Debounced (a fast mouse pass over
// several cells shouldn't fire a fetch per cell) and cached per dStrong (a
// repeated hover never re-fetches).

const definitionCache = new Map();
let hoverTimer = null;
let tooltipEl = null;

function ensureTooltip() {
  if (!tooltipEl) {
    tooltipEl = el("div", { class: "gloss-tooltip", role: "status", "aria-live": "polite" });
    document.body.appendChild(tooltipEl);
  }
  return tooltipEl;
}

function hideTooltip() {
  if (!tooltipEl) return;
  tooltipEl.style.display = "none";
  // Clear the owner marker too, or a re-hover of the same word would look
  // like the tooltip was already showing and navigate on the first click
  // (T51's tap-then-tap rule reads this).
  delete tooltipEl.dataset.forWord;
}

function positionTooltip(target) {
  const tip = ensureTooltip();
  const rect = target.getBoundingClientRect();
  tip.style.left = `${rect.left + window.scrollX}px`;
  tip.style.top = `${rect.bottom + window.scrollY + 6}px`;
}

function cancelGlossPreview() {
  clearTimeout(hoverTimer);
  hideTooltip();
}

// showStaticTooltip puts already-known text in the same tooltip the gloss
// preview uses - no fetch, no debounce. Reuses one surface so a reader never
// has two different kinds of popup, and so keyboard focus reveals the same
// thing hover does.
function showStaticTooltip(target, text) {
  if (!text) return;
  const tip = ensureTooltip();
  positionTooltip(target);
  tip.textContent = text;
  tip.style.display = "block";
}

function scheduleGlossPreview(target, dstrong) {
  clearTimeout(hoverTimer);
  hoverTimer = setTimeout(() => fetchGlossPreview(target, dstrong), 250);
}

async function fetchGlossPreview(target, dstrong) {
  const tip = ensureTooltip();
  positionTooltip(target);

  if (definitionCache.has(dstrong)) {
    tip.textContent = definitionCache.get(dstrong);
    tip.style.display = "block";
    return;
  }

  tip.textContent = "…";
  tip.style.display = "block";
  try {
    const res = await fetch(`/define?dstrong=${encodeURIComponent(dstrong)}`);
    if (!res.ok) {
      hideTooltip();
      return;
    }
    const entry = await res.json();
    const text = entry.translit ? `${entry.gloss} (${entry.translit})` : entry.gloss;
    definitionCache.set(dstrong, text);
    // the hover may have already moved on by the time this resolves
    if (tooltipEl.style.display === "block") tooltipEl.textContent = text;
  } catch {
    hideTooltip();
  }
}

// --- render --------------------------------------------------------------

// citationMarkdown renders one row the way a study note wants it: the word,
// where it is, what it is, and who to credit - on one line, so a pasted
// citation carries its own provenance rather than pointing back at a UI.
function citationMarkdown(c, src) {
  const ref = c.ref ? `${c.ref.book} ${c.ref.chapter}:${c.ref.verse}` : "";
  const bits = [];
  if (c.lemma) bits.push(`lemma ${c.lemma}`);
  if (c.dstrong) bits.push(c.dstrong);
  if (c.grammar) bits.push(c.grammar.split(" (")[0]);
  const grammar = bits.length ? `, ${bits.join(" / ")}` : "";
  const ms = c.manuscripts ? ` ${c.manuscripts}.` : "";
  const credit = src
    ? ` - ${[src.attribution, src.license].filter(Boolean).join(", ")}`
    : "";
  const text = c.text ? `${c.text} - ` : "";
  return `> ${text}${ref} (${c.edition})${grammar}.${ms}${credit}`;
}

// copyText puts a string on the clipboard and confirms it on the button
// itself. Deliberately not a toast: the acknowledgement belongs where the
// click happened.
function copyText(text, btn) {
  const done = () => {
    const was = btn.textContent;
    btn.textContent = "Copied";
    setTimeout(() => { btn.textContent = was; }, 1400);
  };
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).then(done, () => {});
    return;
  }
  const ta = el("textarea", { class: "visually-hidden" });
  ta.value = text;
  document.body.appendChild(ta);
  ta.select();
  try { document.execCommand("copy"); done(); } catch (e) { /* clipboard unavailable */ }
  ta.remove();
}

function iconButton(title, pathSVG, onClick) {
  const b = el("button", { type: "button", class: "iconbtn", title, "aria-label": title });
  b.innerHTML = pathSVG;
  b.addEventListener("click", onClick);
  return b;
}

const ICON_COPY =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true"><rect x="9" y="9" width="11" height="11" rx="1.5"></rect><path d="M6 15H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v1"></path></svg>';
const ICON_INFO =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true"><circle cx="11" cy="11" r="7"></circle><line x1="11" y1="10" x2="11" y2="15"></line><circle cx="11" cy="7.5" r="0.6" fill="currentColor" stroke="none"></circle></svg>';

// provenanceRow is the receipt for one citation: which source, where in it,
// which file, under what licence - plus the citation as Markdown, ready to
// paste. "Cited down to the row" is the whole claim; this is where a reader
// can actually check it.
function provenanceRow(c, src, colspan) {
  const md = citationMarkdown(c, src);
  const mdPanel = el("div", { class: "prov-md", text: md });
  const copyBtn = el("button", { type: "button", class: "btn-secondary prov-copy", text: "Copy" });
  copyBtn.addEventListener("click", () => copyText(md, copyBtn));

  const field = (k, v) =>
    el("div", { class: "prov-field" }, [
      el("div", { class: "prov-k", text: k }),
      el("div", { class: "prov-v", text: v || "-" }),
    ]);

  return el("tr", { class: "prov-row" }, [
    el("td", { colspan: String(colspan) }, [
      el("div", { class: "prov" }, [
        // Edition name, not code, and no source path: the path
        // ("bible-text/KJV/KJV.json") names a file in the corpus checkout that
        // produced the database, which nobody using the hosted tool or an MCP
        // client has. Locator is the part that travels - it addresses the row
        // inside the source, and stays meaningful wherever the reader is.
        field("Source", [(src && src.name) || c.edition, src && src.attribution].filter(Boolean).join(" · ")),
        field("Locator", c.locator),
        field("License", src && src.license),
        el("div", { class: "prov-mdwrap" }, [
          el("div", { class: "prov-k", text: "Copy as Markdown" }),
          mdPanel,
        ]),
        copyBtn,
      ]),
    ]),
  ]);
}

// rowActions is the per-row pair: copy this citation, or open its receipt.
// The drawer is inserted directly after its own row and toggled in place,
// so the provenance stays attached to the thing it describes.
function rowActions(c, src, tbody, colspan) {
  const wrap = el("span", { class: "rowact" });
  const copyBtn = iconButton("Copy citation as Markdown", ICON_COPY, () =>
    copyText(citationMarkdown(c, src), copyBtn)
  );
  let drawer = null;
  const infoBtn = iconButton("Show provenance", ICON_INFO, () => {
    if (drawer) {
      drawer.remove();
      drawer = null;
      infoBtn.classList.remove("on");
      return;
    }
    drawer = provenanceRow(c, src, colspan);
    const host = infoBtn.closest("tr");
    host.after(drawer);
    infoBtn.classList.add("on");
  });
  wrap.appendChild(copyBtn);
  wrap.appendChild(infoBtn);
  return wrap;
}

// labelCells stamps each cell with the column it belongs to.
//
// Below 900px the results table becomes one card per row (style.css), because
// eleven columns do not fit a phone and a header row scrolled off to the left
// labels nothing. In that layout the header text has to travel with the value,
// so it is carried per-cell as data-label and printed by a ::before.
//
// Cells that carry no label (the row ordinal, the actions button) and cells
// with nothing in them are marked instead of labelled: an empty "lemma: -" is
// noise on a phone, where vertical space is the scarce thing.
function labelCells(row, labels) {
  Array.from(row.children).forEach((td, i) => {
    if (labels[i]) td.setAttribute("data-label", labels[i]);
    if (!td.textContent.trim() && !td.firstElementChild) td.classList.add("is-empty");
  });
  return row;
}

const CITATION_LABELS = ["", "ref", "edition", "text", "lemma", "dstrong",
  "grammar", "type", "manuscripts", "confidence", ""];
const WORD_LABELS = ["", "text", "lemma", "dstrong", "gloss", "grammar", "witnesses", "confidence"];

function renderCitations(cs, sources) {
  if (cs.length === 0) {
    resultsEl.appendChild(el("p", { text: "No results." }));
    return;
  }
  const table = el("table", {}, [
    el("thead", {}, [
      el("tr", {}, [
        el("th", { "aria-label": "row marker" }),
        el("th", { text: "ref" }),
        el("th", { text: "edition" }),
        el("th", { text: "text" }),
        el("th", { text: "lemma" }),
        el("th", { text: "dstrong" }),
        el("th", { text: "grammar" }),
        el("th", { text: "type" }),
        el("th", { text: "manuscripts" }),
        el("th", { text: "confidence" }),
        el("th", { "aria-label": "row actions" }),
      ]),
    ]),
  ]);
  const COLSPAN = 11;
  const tbody = el("tbody", {}, []);
  cs.forEach((c, i) => {
    const src = (sources || {})[c.edition];
    const row = el("tr", {}, [
      ordinalCell(i + 1),
      refCell(c.ref, c.edition),
      el("td", { text: c.edition }),
      origCell(c.text, c.translit),
      lemmaCell(c.lemma, c.edition),
      dstrongCell(c.dstrong),
      el("td", { text: c.grammar || "" }),
      el("td", { title: attestationTitle(c.attestation) }, [document.createTextNode(c.attestation || "")]),
      el("td", { class: "mono-cell", text: c.manuscripts || "" }),
      el("td", {}, [confidenceBadge(c.confidence, c.caveat)]),
      el("td", { class: "rowact-cell" }, [rowActions(c, src, tbody, COLSPAN)]),
    ]);
    labelCells(row, CITATION_LABELS);
    tbody.appendChild(row);
    if (c.caveat) {
      const cav = el("tr", {}, [el("td", { colspan: String(COLSPAN), class: "caveat", text: c.caveat })]);
      tbody.appendChild(cav);
    }
  });
  table.appendChild(tbody);
  resultsEl.appendChild(table);
}

// --- the verse panel's words as handles into the apparatus (T51) ---------
//
// Requested directly: hovering a word in the verse should say what it is,
// and clicking it should take you to its row below. The panel used to be
// one flat text node, so the prose and the apparatus were two unconnected
// things a reader had to correlate by counting.
//
// The interaction is the same three lines on every device, because the
// desktop and touch behaviours fall out of one rule - "if the tooltip is
// not already showing this word, show it; otherwise navigate":
//
//   desktop  hover shows the tooltip, so a click navigates immediately
//   touch    no hover, so the first tap shows it and the second navigates
//
// No pointer-type sniffing, no separate touch branch, and a keyboard user
// gets the same two steps via focus then Enter.

// wordSummary is what the tooltip says: enough to know what the word is
// without leaving the verse. Built only from fields the row actually
// carries - a word with no gloss shows no gloss rather than an empty dash.
function wordSummary(w) {
  const grammar = w.grammar ? w.grammar.split(" (")[0] : "";
  return [w.lemma, w.gloss, grammar].filter(Boolean).join(" · ");
}

function verseWordNodes(words) {
  const nodes = [];
  words.forEach((w, i) => {
    if (!w.text) return;
    if (nodes.length > 0) nodes.push(document.createTextNode(" "));

    const detail = wordSummary(w);
    // role="link" not "button": this moves the reader to a place on the
    // page, which is what a link does. The row id is the destination.
    const span = el("span", {
      class: "vw",
      text: w.text,
      tabindex: "0",
      role: "link",
      "aria-label": detail ? `${w.text} - ${detail}` : w.text,
      "aria-describedby": wordRowID(i),
    });

    const showing = () => tooltipEl && tooltipEl.style.display === "block" && tooltipEl.dataset.forWord === String(i);
    const show = () => {
      showStaticTooltip(span, detail || w.text);
      if (tooltipEl) tooltipEl.dataset.forWord = String(i);
    };
    const go = () => {
      hideTooltip();
      focusWordRow(i);
    };

    span.addEventListener("mouseenter", show);
    span.addEventListener("focus", show);
    span.addEventListener("mouseleave", hideTooltip);
    span.addEventListener("blur", hideTooltip);
    span.addEventListener("click", () => (showing() ? go() : show()));
    span.addEventListener("keydown", (ev) => {
      if (ev.key !== "Enter" && ev.key !== " ") return;
      ev.preventDefault();
      // Focus already showed the tooltip, so the key is the second step.
      go();
    });
    nodes.push(span);
  });
  return nodes;
}

function wordRowID(i) {
  return `wordrow-${i}`;
}

// focusWordRow scrolls the apparatus row into view and marks it. The mark
// is removed from any previous row first, so exactly one row is ever
// highlighted - a trail of highlights would say "these are all relevant",
// which is not what a reader asked.
function focusWordRow(i) {
  const row = document.getElementById(wordRowID(i));
  if (!row) return;
  for (const prev of resultsEl.querySelectorAll("tr.vw-target")) prev.classList.remove("vw-target");
  row.classList.add("vw-target");
  // scrollIntoView does not consult prefers-reduced-motion on its own, so
  // ask directly rather than animating at someone who opted out.
  const reduced = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  row.scrollIntoView({ behavior: reduced ? "auto" : "smooth", block: "center" });
}

function renderWords(words) {
  if (words.length === 0) {
    resultsEl.appendChild(el("p", { text: "No results." }));
    return;
  }
  // An interlinear is one verse, so every row would repeat the same ref.
  // It goes in a heading above the table instead, where it is read once.
  const first = words[0];
  if (first && first.ref) {
    resultsEl.appendChild(
      el("div", { class: "verse-panel" }, [
        el("div", { class: "verse-grc", dir: "auto" }, verseWordNodes(words)),
        el("div", { class: "verse-cite" }, [
          document.createTextNode(`${first.ref.book} ${first.ref.chapter}:${first.ref.verse}`),
          document.createTextNode(first.edition ? ` · ${first.edition}` : ""),
        ]),
      ])
    );
    // An English rendering beside the original: the panel is for reading, and
    // for most readers the Greek alone is not yet readable. Fetched
    // separately and appended when it lands, so a slow or missing
    // translation never delays the apparatus - the original is the point,
    // the English is the aid.
    fetchVerseText(first.ref, "KJV").then((text) => {
      if (!text) return;
      const panel = resultsEl.querySelector(".verse-panel");
      if (!panel) return;
      panel.insertBefore(
        el("div", { class: "verse-en" }, [
          el("span", { class: "verse-en-ed", text: "KJV" }),
          document.createTextNode(text),
        ]),
        panel.querySelector(".verse-cite")
      );
    });
  }

  const table = el("table", {}, [
    el("thead", {}, [
      el("tr", {}, [
        el("th", { "aria-label": "row marker" }),
        el("th", { text: "text" }),
        el("th", { text: "lemma" }),
        el("th", { text: "dstrong" }),
        el("th", { text: "gloss" }),
        el("th", { text: "grammar" }),
        el("th", { text: "witnesses" }),
        el("th", { text: "confidence" }),
      ]),
    ]),
  ]);
  const tbody = el("tbody", {}, []);
  words.forEach((w, i) => {
    // id is the destination for the verse panel's click-through (T51).
    const row = el("tr", { id: wordRowID(i) }, [
      ordinalCell(i + 1),
      origCell(w.text, w.translit),
      lemmaCell(w.lemma, w.edition),
      dstrongCell(w.dstrong),
      el("td", { text: w.gloss || "" }),
      grammarCell(w.grammar),
      attestationCell(w.attestation, w.manuscripts),
      el("td", {}, [confidenceBadge(w.confidence, w.caveat)]),
    ]);
    labelCells(row, WORD_LABELS);
    tbody.appendChild(row);
    if (w.caveat) {
      const cav = el("tr", {}, [el("td", { colspan: String(WORD_LABELS.length), class: "caveat", text: w.caveat })]);
      tbody.appendChild(cav);
    }
  });
  table.appendChild(tbody);
  resultsEl.appendChild(table);
}

// grammarCell splits "V-2API-1P (Function=Verb; Tense=2nd Aorist; ...)" into
// the code and its expansion, stacked. The code is what a reader scans down
// the column; the expansion is what they read when one row matters. Inline,
// the parenthetical swamped every other column.
function grammarCell(grammar) {
  const td = el("td", { class: "gram" });
  if (!grammar) return td;
  const open = grammar.indexOf(" (");
  if (open === -1) {
    td.appendChild(el("div", { class: "gram-code", text: grammar }));
    return td;
  }
  td.appendChild(el("div", { class: "gram-code", text: grammar.slice(0, open) }));
  const expansion = grammar.slice(open + 2).replace(/\)$/, "").replace(/Function=/, "");
  td.appendChild(el("div", { class: "gram-exp", text: expansion }));
  return td;
}

function renderEntry(e) {
  const heading = el("div", { class: "entry-heading" }, [
    el("span", { class: "entry-dstrong", text: e.dstrong }),
    el("span", { class: "entry-lemma", dir: "auto", text: e.lemma || "" }),
  ]);
  if (e.translit) heading.appendChild(el("span", { class: "entry-translit", text: e.translit }));

  const card = el("div", { class: "entry-card" }, [
    heading,
    el("div", { class: "entry-gloss", text: e.gloss || "" }),
  ]);
  if (e.definition) {
    // innerHTML, not textContent, deliberately: this string only ever
    // comes from our own bundled, static lexicon data (Abbott-Smith via
    // STEPBible's TBESG file) - never a request parameter or any other
    // user-controllable input - and the source data itself embeds real
    // markup (<b> headwords, <BR/> line breaks) meant to render. No
    // injection surface here to sanitize against.
    // TBESG's own conventions, rendered rather than leaked. "__" is its
    // indent marker for a nested sense, and <ref='Book.C.V'> marks a
    // scripture citation - an unknown element, so without this it renders as
    // inert text. Turning each into a real link is the whole point: the
    // lexicon's own citations become navigation into the corpus, which is
    // what keeps an editor's summary one click from the evidence.
    const def = el("div", { class: "entry-definition", html: e.definition.replace(/__/g, '<span class="def-indent"></span>') });
    // NOT converted to links here, deliberately. TBESG writes citations as
    // <ref='Mrk.10.38, 39'>, which is not valid HTML - there is no attribute
    // name - so the browser's parser folds the reference into the tag name
    // AND nests everything that follows inside the first such element.
    // Replacing it therefore swallows the rest of the entry, flattening the
    // bold sense headings and the numbering into one link (verified: it
    // destroyed the structure). Making these clickable needs the markup
    // parsed server-side, before a browser parser touches it - filed rather
    // than bodged, since the citations still read correctly as text.
    card.appendChild(def);
  } else {
    card.appendChild(
      el("div", { class: "caveat" }, [
        document.createTextNode(
          "No fuller definition for this entry - Hebrew definitions are withheld pending permission (T34); only gloss is ever returned for those."
        ),
      ])
    );
  }

  // A lexicon entry is an editor's summary; the corpus is the evidence. The
  // most prominent action here therefore routes to the concordance rather
  // than ending at the definition - the UI expression of "words of scripture
  // are defined by scripture", so the shortcut this page offers is always
  // one click from the thing that checks it.
  const rail = el("aside", { class: "entry-rail" }, [
    el("div", { class: "rail-label", text: "In the corpus" }),
  ]);
  const railCount = el("div", { class: "rail-count" });
  rail.appendChild(railCount);
  rail.appendChild(
    el("p", {
      class: "rail-note",
      text: "A lexicon entry is a summary written by an editor. The corpus is the evidence - read every use before settling the sense.",
    })
  );

  const corpus = e.language === "hbo" || e.language === "heb" ? "TAHOT" : "TAGNT";
  if (e.dstrong) {
    const go = xlink("See every occurrence", () =>
      crossLinkTo("concord", { query: e.dstrong, corpus, by: "dstrong" })
    );
    go.className = "btn-concord";
    rail.appendChild(go);
  }

  resultsEl.appendChild(el("div", { class: "entry-layout" }, [card, rail]));

  // How much evidence stands behind the entry, fetched after the card is up
  // so a slow tally never delays the definition itself.
  if (e.dstrong) {
    fetchCount(e.dstrong, corpus, "dstrong").then((tally) => {
      if (!tally || !tally.total) return;
      railCount.appendChild(el("div", { class: "rail-n", text: tally.total.toLocaleString() }));
      railCount.appendChild(
        el("div", { class: "rail-n-lab", text: tally.total === 1 ? "occurrence" : "occurrences" })
      );
      const bars = byBookBars(tally.by_book, 7);
      if (bars) rail.appendChild(bars);
      const btn = rail.querySelector(".btn-concord");
      if (btn) btn.textContent = `See all ${tally.total.toLocaleString()} occurrences`;
    });
  }
}

function renderSources(sources) {
  const codes = Object.keys(sources);
  if (codes.length === 0) return;
  sourcesEl.appendChild(el("h2", { text: "colophon" }));
  for (const code of codes) {
    const s = sources[code];
    const row = el("div", { class: "source-row" }, [
      el("span", { class: "code", text: code }),
      el("span", { class: "srcname", text: s.name || code }),
    ]);
    if (s.homepage_url) {
      row.appendChild(el("a", { href: s.homepage_url, target: "_blank", rel: "noopener", text: "source" }));
    }
    if (s.license) {
      row.appendChild(el("span", { class: "badge", text: s.license }));
    }
    sourcesEl.appendChild(row);
  }
}

// Count first: answer "how many?" without asking for the rows. This is the
// escape hatch the over-cap refusal points at, so it is also a control the
// reader can reach before hitting the cap at all.
const countBtn = document.getElementById("countBtn");
if (countBtn) {
  countBtn.addEventListener("click", async () => {
    const query = fieldValue("concord", "query");
    const corpus = fieldValue("concord", "corpus");
    if (!query || !corpus) {
      statusEl.textContent = "Enter a query and a corpus to count.";
      statusEl.classList.add("error");
      return;
    }
    statusEl.textContent = "counting...";
    statusEl.classList.remove("error");
    resultsEl.innerHTML = "";
    sourcesEl.innerHTML = "";
    const tally = await fetchCount(query, corpus, fieldValue("concord", "by"));
    statusEl.textContent = "";
    if (!tally) {
      statusEl.textContent = "That query could not be counted.";
      statusEl.classList.add("error");
      return;
    }
    resultsEl.appendChild(
      el("div", { class: "result-bar" }, [
        el("div", { class: "result-what", text: describeQuery("concord") }),
        el("div", { class: "cof", text: "tally only · never capped" }),
      ])
    );
    const panel = el("div", { class: "overcap tally" }, [
      el("div", { class: "overcap-head" }, [
        el("div", { class: "overcap-n", text: tally.total.toLocaleString() }),
        el("div", { class: "overcap-lab", text: tally.total === 1 ? "occurrence" : "occurrences" }),
      ]),
    ]);
    const bars = byBookBars(tally.by_book, 12);
    if (bars) panel.appendChild(bars);
    resultsEl.appendChild(panel);
  });
}

document.getElementById("printBtn").addEventListener("click", () => window.print());
