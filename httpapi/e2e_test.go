package httpapi_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/jrainsberger/orthotomeo/engine"
	"github.com/jrainsberger/orthotomeo/httpapi"
)

// newE2EContext starts a real (headless) Chrome/Chromium instance via
// chromedp - one context, one browser tab, for the whole test. Deliberately
// does NOT run a separate short-lived "probe" call first: chromedp ties a
// tab's lifetime to whichever context first navigated it, and cancelling
// even a child WithTimeout context used only for a probe tears down that
// tab - confirmed directly (a two-call probe-then-act version failed every
// real action afterward with "context canceled", even though the second
// call used its own fresh child context). One context, one Run call's worth
// of actions, is the shape that actually works.
func newE2EContext(t *testing.T) context.Context {
	t.Helper()
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), chromedp.DefaultExecAllocatorOptions[:]...)
	t.Cleanup(allocCancel)
	ctx, cancel := chromedp.NewContext(allocCtx)
	t.Cleanup(cancel)
	return ctx
}

// skipIfNoBrowser classifies a chromedp error: a browser-launch failure
// (no Chrome/Chromium found - the case a machine without a browser install
// hits) is skipped, not failed, so `go test ./...` stays green there; any
// other error is a real test failure and must not be silently swallowed.
func skipIfNoBrowser(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	msg := err.Error()
	for _, s := range []string{"executable file not found", "no such file or directory", "cannot find the file", "exec:"} {
		if strings.Contains(msg, s) {
			t.Skipf("no usable Chrome/Chromium found, skipping E2E test: %v", err)
		}
	}
	t.Fatalf("chromedp run: %v", err)
}

// TestE2EIndexPageLoadsSearchForm is the baseline smoke check: the real
// embedded index.html actually renders a working search form in a real
// browser, not just "the HTTP response was 200."
func TestE2EIndexPageLoadsSearchForm(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var title string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Title(&title),
	)
	skipIfNoBrowser(t, err)
	if title != "orthotomeo" {
		t.Errorf("title = %q, want orthotomeo", title)
	}
}

// TestE2EInterlinearSearchRendersResultsTable drives the real UI end to end:
// pick "interlinear" mode (which shows/hides fields via app.js's real change listener,
// not simulated), fill the ref + corpus fields, submit, and confirm the
// results table that comes back from a real fetch() to /interlinear actually
// renders the expected word. T48 collapsed the old parse/attest/interlinear
// pills into this one mode. This is the one thing httpapi_test.go's
// handler-level tests structurally cannot prove - that the DOM, the mode
// switching, and the fetch/render JS in app.js actually work together in a
// real browser.
func TestE2EInterlinearSearchRendersResultsTable(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var resultsText string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		// Real change event, not just a property set - app.js's mode
		// listener (showFieldsFor) must actually fire to reveal the
		// corpus/word fields, same as a real user picking the dropdown.
		chromedp.Evaluate(`(() => {
			const sel = document.querySelector('#mode');
			sel.value = 'interlinear';
			sel.dispatchEvent(new Event('change'));
		})()`, nil),
		chromedp.WaitVisible(`[data-field="corpus"].active`),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.SetValue(`select[name="corpus"]`, "TAGNT", chromedp.ByQuery),
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		chromedp.Text(`#results`, &resultsText, chromedp.ByQuery),
	)
	skipIfNoBrowser(t, err)
	if !strings.Contains(resultsText, "G0859") {
		t.Errorf("results table text = %q, want it to contain G0859", resultsText)
	}
	if !strings.Contains(resultsText, "MAT 26:28") {
		t.Errorf("results table text = %q, want it to contain the verse-panel reference MAT 26:28", resultsText)
	}
}

// TestE2EVerseSearchReadsMultiSelectEditions is the direct test for the
// editions checkbox group - app.js's submit handler gathers every CHECKED
// box sharing name="editions", not a <select multiple> (switched away from
// that: a plain click on a native multi-select silently deselects
// everything else, confirmed live - a real trap for a user trying to pick
// more than one edition, and confusing enough on its own screenshot review
// that it looked like a stale-build bug at first). Clicks the ASV checkbox
// (KJV is checked by default in index.html) via a real click - the same
// interaction a user performs - then confirms BOTH editions round-trip
// through a real fetch to /verse.
func TestE2EVerseSearchReadsMultiSelectEditions(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var resultsText string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		// mode defaults to "read", so its fields are already active - just
		// check a second edition (KJV is already checked by default).
		chromedp.Click(`input[name="editions"][value="ASV"]`, chromedp.ByQuery),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		chromedp.Text(`#results`, &resultsText, chromedp.ByQuery),
	)
	skipIfNoBrowser(t, err)
	// buildFixture only seeds KJV verse_text (no ASV row exists for
	// Mat.26.28), so ASV must come back as its own Flagged placeholder
	// Citation (T15's "an edition with no counterpart still produces a
	// Citation" contract) - both edition codes appearing in the results
	// table proves both were actually sent, not just the first.
	if !strings.Contains(resultsText, "KJV") {
		t.Errorf("results table text = %q, want it to contain KJV", resultsText)
	}
	if !strings.Contains(resultsText, "ASV") {
		t.Errorf("results table text = %q, want it to contain ASV - the multi-select must have sent both editions, not just the first", resultsText)
	}
}

// TestE2EVerseRefCellIsPlainTextNotACrossLink is the direct regression test
// for a real bug found in use: a /verse citation's edition is a verse-text
// edition (KJV/ASV/WEB/Brenton), never one of the four word-tagged corpora
// /interlinear accepts. refCell used to build an interlinear cross-link
// from ANY truthy corpus/edition, so clicking a KJV ref set the corpus
// <select> to "KJV" - an option that doesn't exist - leaving it blank and
// making the follow-up request fail with `missing required query param
// "corpus"`. The ref cell must render as plain text for a non-word-corpus
// edition instead of a broken link.
func TestE2EVerseRefCellIsPlainTextNotACrossLink(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var xlinkCount int
	var refText string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelectorAll('#results tbody tr td:nth-child(2) a.xlink').length`, &xlinkCount),
		chromedp.Text(`#results tbody tr td:nth-child(2)`, &refText, chromedp.ByQuery),
	)
	skipIfNoBrowser(t, err)
	if xlinkCount != 0 {
		t.Errorf("ref cell has %d cross-link(s), want 0 - a KJV verse-text citation has no valid interlinear corpus to link into", xlinkCount)
	}
	if !strings.Contains(refText, "MAT.26.28") {
		t.Errorf("ref cell text = %q, want it to still show the plain ref", refText)
	}
}

// TestE2EDStrongLinkNavigatesToDefine is the direct test for the flagged
// UX gap: a dStrong cell in a word/concord result must be a real,
// clickable cross-link into define mode, landing on the full gloss +
// definition, not a dead-end piece of text a reader has to retype
// elsewhere.
func TestE2EDStrongLinkNavigatesToDefine(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var mode, entryText string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Evaluate(`(() => {
			const sel = document.querySelector('#mode');
			sel.value = 'interlinear';
			sel.dispatchEvent(new Event('change'));
		})()`, nil),
		chromedp.WaitVisible(`[data-field="corpus"].active`),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.SetValue(`select[name="corpus"]`, "TAGNT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="word"]`, "2", chromedp.ByQuery), // scope to the single G0859 word, so the row selectors below are unambiguous
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		// interlinear row columns: ordinal, text, lemma, dstrong, gloss, grammar, witnesses, confidence
		chromedp.Click(`#results tbody tr td:nth-child(4) a.xlink`, chromedp.ByQuery),
		chromedp.WaitVisible(`.entry-card`, chromedp.ByQuery),
		chromedp.Value(`#mode`, &mode, chromedp.ByID),
		chromedp.Text(`.entry-card`, &entryText, chromedp.ByQuery),
	)
	skipIfNoBrowser(t, err)
	if mode != "define" {
		t.Errorf("mode = %q, want define after clicking the dStrong link", mode)
	}
	if !strings.Contains(entryText, "forgiveness") {
		t.Errorf("entry card text = %q, want it to contain the resolved gloss", entryText)
	}
}

// TestE2ELemmaLinkNavigatesToConcord is the concordance-workflow cross-link:
// clicking a lemma must search every other occurrence of it, not require
// retyping the lemma into concord mode by hand.
func TestE2ELemmaLinkNavigatesToConcord(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var mode, resultsText string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Evaluate(`(() => {
			const sel = document.querySelector('#mode');
			sel.value = 'interlinear';
			sel.dispatchEvent(new Event('change'));
		})()`, nil),
		chromedp.WaitVisible(`[data-field="corpus"].active`),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.SetValue(`select[name="corpus"]`, "TAGNT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="word"]`, "2", chromedp.ByQuery), // scope to the single G0859 word, so the row selectors below are unambiguous
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		// interlinear row columns: ordinal, text, lemma, dstrong, gloss, grammar, witnesses, confidence
		chromedp.Click(`#results tbody tr td:nth-child(3) a.xlink`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		chromedp.Value(`#mode`, &mode, chromedp.ByID),
		chromedp.Text(`#results`, &resultsText, chromedp.ByQuery),
	)
	skipIfNoBrowser(t, err)
	if mode != "concord" {
		t.Errorf("mode = %q, want concord after clicking the lemma link", mode)
	}
	if !strings.Contains(resultsText, "G0859") {
		t.Errorf("results text = %q, want the concordance result for the clicked lemma", resultsText)
	}
}

// TestE2EBackLinkRestoresPriorResults proves the one-level history actually
// undoes a cross-link jump - without it, clicking into a definition from a
// result row would strand the reader with no way back except re-running
// the original search from scratch.
func TestE2EBackLinkRestoresPriorResults(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var modeAfterBack, resultsAfterBack string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Evaluate(`(() => {
			const sel = document.querySelector('#mode');
			sel.value = 'interlinear';
			sel.dispatchEvent(new Event('change'));
		})()`, nil),
		chromedp.WaitVisible(`[data-field="corpus"].active`),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.SetValue(`select[name="corpus"]`, "TAGNT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="word"]`, "2", chromedp.ByQuery), // scope to the single G0859 word, so the row selectors below are unambiguous
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		// interlinear row columns: ordinal, text, lemma, dstrong, gloss, grammar, witnesses, confidence
		chromedp.Click(`#results tbody tr td:nth-child(4) a.xlink`, chromedp.ByQuery),
		chromedp.WaitVisible(`.entry-card`, chromedp.ByQuery),
		chromedp.WaitVisible(`#backLink`, chromedp.ByID),
		chromedp.Click(`#backLink`, chromedp.ByID),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		chromedp.Value(`#mode`, &modeAfterBack, chromedp.ByID),
		chromedp.Text(`#results`, &resultsAfterBack, chromedp.ByQuery),
	)
	skipIfNoBrowser(t, err)
	if modeAfterBack != "interlinear" {
		t.Errorf("mode after back = %q, want interlinear (the mode before the cross-link jump)", modeAfterBack)
	}
	if !strings.Contains(resultsAfterBack, "G0859") {
		t.Errorf("results after back = %q, want the original interlinear results restored", resultsAfterBack)
	}
}

// TestE2EDStrongHoverShowsGlossTooltip is the direct test for the hover
// preview - dispatches a real "mouseenter" event (the same technique used
// elsewhere in this file for the mode <select>'s change listener) rather
// than attempting a literal mouse move, since what's under test is
// app.js's event-handling logic, not the browser's own pointer simulation.
func TestE2EDStrongHoverShowsGlossTooltip(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var tooltipText string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Evaluate(`(() => {
			const sel = document.querySelector('#mode');
			sel.value = 'interlinear';
			sel.dispatchEvent(new Event('change'));
		})()`, nil),
		chromedp.WaitVisible(`[data-field="corpus"].active`),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.SetValue(`select[name="corpus"]`, "TAGNT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="word"]`, "2", chromedp.ByQuery), // scope to the single G0859 word, so the row selectors below are unambiguous
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		// interlinear row columns: ordinal, text, lemma, dstrong, gloss, grammar, witnesses, confidence
		chromedp.Evaluate(`document.querySelector('#results tbody tr td:nth-child(4) a.xlink').dispatchEvent(new Event('mouseenter'))`, nil),
		chromedp.Sleep(600*time.Millisecond), // past the 250ms debounce + a real fetch round trip
		chromedp.Text(`.gloss-tooltip`, &tooltipText, chromedp.ByQuery),
	)
	skipIfNoBrowser(t, err)
	if !strings.Contains(tooltipText, "forgiveness") {
		t.Errorf("tooltip text = %q, want it to contain the resolved gloss", tooltipText)
	}
}

// TestE2EAttestationBadgeIsVisibleAndReachable is the T48 acceptance test.
//
// The decision was that the attestation code shows inline while the full
// manuscript list stays one interaction away. Both halves matter and both
// can regress silently: drop the badge and every word looks unanimously
// attested, which is a false negative on the divergence the corpus exists
// to preserve; make the manuscript list mouse-only and the detail is gone
// for keyboard users with nothing on screen to say so.
//
// So this drives the keyboard path specifically - a real focus event, not
// a hover - and asserts the editions come back.
func TestE2EAttestationBadgeIsVisibleAndReachable(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var badgeText, badgeLabel, tabIndex, tooltipText string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Evaluate(`(() => {
			const sel = document.querySelector('#mode');
			sel.value = 'interlinear';
			sel.dispatchEvent(new Event('change'));
		})()`, nil),
		chromedp.WaitVisible(`[data-field="corpus"].active`),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.SetValue(`select[name="corpus"]`, "TAGNT", chromedp.ByQuery),
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		// Visible on the row without any interaction at all.
		chromedp.Text(`#results tbody tr .badge.attest`, &badgeText, chromedp.ByQuery),
		chromedp.AttributeValue(`#results tbody tr .badge.attest`, "aria-label", &badgeLabel, nil),
		chromedp.AttributeValue(`#results tbody tr .badge.attest`, "tabindex", &tabIndex, nil),
		// Keyboard path: focus, not mouseenter.
		chromedp.Evaluate(`document.querySelector('#results tbody tr .badge.attest').dispatchEvent(new Event('focus'))`, nil),
		chromedp.Text(`.gloss-tooltip`, &tooltipText, chromedp.ByQuery),
	)
	skipIfNoBrowser(t, err)

	if badgeText != "NKO" {
		t.Errorf("badge text = %q, want the fixture's attestation code NKO shown inline", badgeText)
	}
	if tabIndex != "0" {
		t.Errorf("badge tabindex = %q, want 0 - the badge must be reachable by keyboard", tabIndex)
	}
	// The code is not the only carrier of meaning: the label spells it out.
	if !strings.Contains(badgeLabel, "Nestle-Aland") {
		t.Errorf("badge aria-label = %q, want the Type letters expanded into edition names", badgeLabel)
	}
	if !strings.Contains(tooltipText, "NA28+TR+Byz") {
		t.Errorf("tooltip on focus = %q, want the fixture's manuscript list", tooltipText)
	}
}

// TestE2EVerseWordHoverAndClickThrough is the T51 acceptance test: hovering
// a word in the verse panel says what it is, and clicking takes the reader
// to its row in the apparatus below.
//
// It also pins the tap rule, which is the part most likely to rot. One
// rule drives both devices - show the tooltip if it is not already showing
// this word, otherwise navigate - so on desktop the hover has already
// shown it and the first click navigates, while on touch the first tap
// shows and the second navigates. Assert the desktop path here (a real
// mouseenter, then a click) plus the cold-click path with no hover, which
// is what a phone actually does.
func TestE2EVerseWordHoverAndClickThrough(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	toWordMode := chromedp.Tasks{
		chromedp.Navigate(ts.URL + "/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Evaluate(`(() => {
			const sel = document.querySelector('#mode');
			sel.value = 'interlinear';
			sel.dispatchEvent(new Event('change'));
		})()`, nil),
		chromedp.WaitVisible(`[data-field="corpus"].active`),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.SetValue(`select[name="corpus"]`, "TAGNT", chromedp.ByQuery),
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
	}

	var wordCount int
	var tooltipText, targetAfterHoverClick, targetAfterColdClick string
	err = chromedp.Run(runCtx,
		toWordMode,
		// The panel is per-word, not one flat text node.
		chromedp.Evaluate(`document.querySelectorAll('.verse-grc .vw').length`, &wordCount),

		// Desktop: hover reveals the summary...
		chromedp.Evaluate(`document.querySelectorAll('.verse-grc .vw')[1].dispatchEvent(new Event('mouseenter'))`, nil),
		chromedp.Text(`.gloss-tooltip`, &tooltipText, chromedp.ByQuery),
		// ...and because it is already showing, one click navigates.
		chromedp.Evaluate(`document.querySelectorAll('.verse-grc .vw')[1].click()`, nil),
		chromedp.Evaluate(`(document.querySelector('tr.vw-target') || {}).id || ''`, &targetAfterHoverClick),

		// Touch: no hover at all, so the first click must NOT navigate.
		toWordMode,
		chromedp.Evaluate(`document.querySelectorAll('.verse-grc .vw')[1].click()`, nil),
		chromedp.Evaluate(`(document.querySelector('tr.vw-target') || {}).id || ''`, &targetAfterColdClick),
	)
	skipIfNoBrowser(t, err)

	if wordCount != 2 {
		t.Errorf("verse panel has %d interactive words, want 2 (the fixture's two)", wordCount)
	}
	if !strings.Contains(tooltipText, "ἄφεσις") {
		t.Errorf("hover tooltip = %q, want the word's lemma", tooltipText)
	}
	if !strings.Contains(tooltipText, "forgiveness") {
		t.Errorf("hover tooltip = %q, want the gloss alongside the lemma", tooltipText)
	}
	if targetAfterHoverClick != "wordrow-1" {
		t.Errorf("row targeted after hover+click = %q, want wordrow-1 - a click after hover should navigate", targetAfterHoverClick)
	}
	if targetAfterColdClick != "" {
		t.Errorf("row targeted after a cold click = %q, want none - the first tap should reveal, not navigate", targetAfterColdClick)
	}
}

// TestE2EVerseNavigationStepsAndStops is T50 through the real UI: the Next
// button must actually move the reader to the next verse, and the corpus
// edge must be stated rather than silently missing.
//
// The fixture holds MAT 26:28 and 26:29, with TAGNT words only on 26:28.
// So Verse mode can step forward and Interlinear mode cannot, from the same
// reference - which is the scoping the engine exists to answer.
func TestE2EVerseNavigationStepsAndStops(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var navText, resultsAfterNext, verseFieldAfterNext, interlinearEndText string
	err = chromedp.Run(runCtx,
		// --- Verse mode: a real step forward ---
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`.vnav`, chromedp.ByQuery),
		chromedp.Text(`.vnav`, &navText, chromedp.ByQuery),
		// The Next button is the only one here: 26:28 is the first verse on
		// this spine, so Prev is the stated-edge span.
		chromedp.Click(`.vnav button.nav-btn`, chromedp.ByQuery),
		chromedp.Sleep(300*time.Millisecond),
		chromedp.Text(`#results`, &resultsAfterNext, chromedp.ByQuery),
		chromedp.Value(`input[name="verse"]`, &verseFieldAfterNext, chromedp.ByQuery),

		// --- Interlinear mode: same reference, no next, and it says why ---
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Evaluate(`(() => {
			const sel = document.querySelector('#mode');
			sel.value = 'interlinear';
			sel.dispatchEvent(new Event('change'));
		})()`, nil),
		chromedp.WaitVisible(`[data-field="corpus"].active`),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.SetValue(`select[name="corpus"]`, "TAGNT", chromedp.ByQuery),
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`.vnav`, chromedp.ByQuery),
		chromedp.Text(`.vnav`, &interlinearEndText, chromedp.ByQuery),
	)
	skipIfNoBrowser(t, err)

	if !strings.Contains(navText, "MAT 26:29") {
		t.Errorf("nav = %q, want a Next button labelled with the real neighbour", navText)
	}
	if verseFieldAfterNext != "29" {
		t.Errorf("verse field after Next = %q, want 29 - the button must actually move the reader", verseFieldAfterNext)
	}
	if !strings.Contains(resultsAfterNext, "fruit of the vine") {
		t.Errorf("results after Next = %q, want the next verse's text", resultsAfterNext)
	}
	// The corpus edge is stated, and names the corpus rather than leaving a
	// reader to guess why the button is gone.
	if !strings.Contains(interlinearEndText, "TAGNT") {
		t.Errorf("interlinear-mode nav = %q, want the edge stated with the corpus named", interlinearEndText)
	}
}

// TestE2EReadModeHandlesBothSingleVerseAndRange drives the collapse through
// a real browser: one pill, one set of fields, and the "through" boxes
// decide whether the client asks /verse or /passage.
//
// This is the test that would have caught the original bug. Verse and
// Passage each worked perfectly in isolation, which is why nothing failed -
// what was wrong was that they produced the same result, and only a
// comparison shows that. So this asserts the two branches actually differ.
func TestE2EReadModeHandlesBothSingleVerseAndRange(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	// The fixture holds MAT 26:28 and 26:29, both with KJV text.
	// endVs == "" means leave the "through" boxes untouched, which is the
	// state a reader arrives in - each fill re-navigates, so they start
	// blank. (SetValue cannot write an empty string, and clearing them
	// manually would test a different thing than the default.)
	fill := func(endVs string) chromedp.Tasks {
		tasks := chromedp.Tasks{
			chromedp.Navigate(ts.URL + "/app/"),
			chromedp.WaitVisible(`#search`, chromedp.ByID),
			chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
			chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
			chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		}
		if endVs != "" {
			tasks = append(tasks, chromedp.SetValue(`input[name="end_verse"]`, endVs, chromedp.ByQuery))
		}
		return append(tasks,
			chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
			chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		)
	}

	var singleRows, rangeRows int
	var singleHasNav, rangeHasNav bool
	err = chromedp.Run(runCtx,
		// Blank range -> one verse, via /verse, so it keeps its navigation.
		fill(""),
		chromedp.Evaluate(`document.querySelectorAll('#results tbody tr').length`, &singleRows),
		chromedp.Evaluate(`!!document.querySelector('.vnav')`, &singleHasNav),

		// Range end alone is enough - the chapter is inferred from the start,
		// so "through verse 29" does not require retyping 26.
		fill("29"),
		chromedp.Evaluate(`document.querySelectorAll('#results tbody tr').length`, &rangeRows),
		chromedp.Evaluate(`!!document.querySelector('.vnav')`, &rangeHasNav),
	)
	skipIfNoBrowser(t, err)

	if singleRows != 1 {
		t.Errorf("blank range returned %d rows, want 1 - it should read a single verse", singleRows)
	}
	if rangeRows != 2 {
		t.Errorf("range 26:28-29 returned %d rows, want 2 - the end verse alone should widen the read", rangeRows)
	}
	if rangeRows == singleRows {
		t.Error("reading a verse and reading a range gave the same result - the exact bug the collapse exists to prevent")
	}
	// Navigation applies to a single verse and is inapplicable to a range:
	// a range has no one "next verse".
	if !singleHasNav {
		t.Error("single-verse read has no prev/next; reading one verse should still navigate")
	}
	if rangeHasNav {
		t.Error("a range showed prev/next; there is no single next verse for a range, so the bar should be absent rather than empty")
	}
}

// TestE2EBrowserBackRestoresPriorResults is T54's core case: the BROWSER's
// Back button, not the in-app link.
//
// Before T54 the app never touched location, so this button left the app
// entirely and discarded the query. The in-app "‹ back" link worked, which
// is precisely what made the gap easy to miss - the affordance a developer
// clicks while testing was the one that worked, and the button every reader
// reaches for first was the one that did not.
func TestE2EBrowserBackRestoresPriorResults(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var urlAfterSearch, modeAfterBack, resultsAfterBack, urlAfterBack string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Evaluate(`(() => {
			const sel = document.querySelector('#mode');
			sel.value = 'interlinear';
			sel.dispatchEvent(new Event('change'));
		})()`, nil),
		chromedp.WaitVisible(`[data-field="corpus"].active`),
		chromedp.SetValue(`input[name="book"]`, "MAT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="chapter"]`, "26", chromedp.ByQuery),
		chromedp.SetValue(`input[name="verse"]`, "28", chromedp.ByQuery),
		chromedp.SetValue(`select[name="corpus"]`, "TAGNT", chromedp.ByQuery),
		chromedp.SetValue(`input[name="word"]`, "2", chromedp.ByQuery),
		chromedp.Click(`#search button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		chromedp.Location(&urlAfterSearch),

		// Cross-link into define, then use the real browser Back.
		chromedp.Click(`#results tbody tr td:nth-child(4) a.xlink`, chromedp.ByQuery),
		chromedp.WaitVisible(`.entry-card`, chromedp.ByQuery),
		chromedp.NavigateBack(),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		chromedp.Value(`#mode`, &modeAfterBack, chromedp.ByID),
		chromedp.Text(`#results`, &resultsAfterBack, chromedp.ByQuery),
		chromedp.Location(&urlAfterBack),
	)
	skipIfNoBrowser(t, err)

	// The search put its state in the address bar, which is what makes it
	// shareable and what Back has to return to.
	if !strings.Contains(urlAfterSearch, "mode=interlinear") || !strings.Contains(urlAfterSearch, "book=MAT") {
		t.Errorf("URL after search = %q, want the query encoded in it", urlAfterSearch)
	}
	if modeAfterBack != "interlinear" {
		t.Errorf("mode after browser Back = %q, want interlinear", modeAfterBack)
	}
	if !strings.Contains(resultsAfterBack, "G0859") {
		t.Errorf("results after browser Back = %q, want the original results restored", resultsAfterBack)
	}
	if urlAfterBack != urlAfterSearch {
		t.Errorf("URL after Back = %q, want it back at %q", urlAfterBack, urlAfterSearch)
	}
}

// TestE2EDeepLinkLoadsStateOnColdPage is the other half of T54: once a URL
// carries the query, someone will paste it. A cold page must run it rather
// than showing the default form, or the shared link is a lie.
func TestE2EDeepLinkLoadsStateOnColdPage(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var resultsText, bookField string
	var backHidden bool
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/?mode=interlinear&book=MAT&chapter=26&verse=28&corpus=TAGNT"),
		chromedp.WaitVisible(`#results table`, chromedp.ByQuery),
		chromedp.Text(`#results`, &resultsText, chromedp.ByQuery),
		chromedp.Value(`input[name="book"]`, &bookField, chromedp.ByQuery),
		chromedp.Evaluate(`document.getElementById('backLink').hidden`, &backHidden),
	)
	skipIfNoBrowser(t, err)

	if !strings.Contains(resultsText, "G0859") {
		t.Errorf("deep link results = %q, want the linked query to have run", resultsText)
	}
	if bookField != "MAT" {
		t.Errorf("book field = %q, want the URL's value populated into the form", bookField)
	}
	// Arriving by URL means nothing of ours is behind the reader, so the
	// in-app back affordance must not claim otherwise.
	if !backHidden {
		t.Error("back link is visible on a cold deep link; there is no in-app history to go back to")
	}
}

// TestE2EBookDatalistPopulatesFromRealRegistry is the direct test for the
// book-field autocomplete: confirms the <datalist> is actually populated by
// the real GET /books fetch on page load (not just that the endpoint
// returns data - httpapi_test.go's TestBooksEndpoint already covers that),
// and that a known code from the real registry is present.
func TestE2EBookDatalistPopulatesFromRealRegistry(t *testing.T) {
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer e.Close()
	ts := httptest.NewServer(httpapi.New(e).Handler())
	defer ts.Close()

	runCtx, cancel := context.WithTimeout(newE2EContext(t), 20*time.Second)
	defer cancel()

	var optionCount int
	var firstOptionValue string
	err = chromedp.Run(runCtx,
		chromedp.Navigate(ts.URL+"/app/"),
		chromedp.WaitVisible(`#search`, chromedp.ByID),
		chromedp.Poll(`document.querySelectorAll('#books option').length === 66`, nil, chromedp.WithPollingTimeout(5*time.Second)),
		chromedp.Evaluate(`document.querySelectorAll('#books option').length`, &optionCount),
		chromedp.Evaluate(`document.querySelector('#books option').value`, &firstOptionValue),
	)
	skipIfNoBrowser(t, err)
	if optionCount != 66 {
		t.Errorf("datalist option count = %d, want 66", optionCount)
	}
	if firstOptionValue != "GEN" {
		t.Errorf("first option value = %q, want GEN", firstOptionValue)
	}
}
