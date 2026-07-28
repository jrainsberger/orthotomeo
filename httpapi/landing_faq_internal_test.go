package httpapi

import (
	"encoding/json"
	"regexp"

	"strings"
	"testing"
)

// The landing page states its FAQ twice: once as visible HTML and once as
// schema.org FAQPage JSON-LD for search engines. Two hand-maintained copies
// of the same content drift, and the drift is invisible - the page still
// renders, the structured data still validates, and the version a search
// engine quotes silently stops being the version a reader sees.
//
// These tests fail the build instead. Added with T52, which added the
// seventh question (the ESV/licensing answer) and had to touch both copies.

var (
	ldJSONRe  = regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`)
	faqItemRe = regexp.MustCompile(`(?s)<div class="faq-item">\s*<h3>(.*?)</h3>\s*<p>(.*?)</p>`)
)

// landingHTML reads the embedded landing page - the same bytes the server
// serves, not a copy on disk that could be stale.
func landingHTML(t *testing.T) string {
	t.Helper()
	b, err := staticFiles.ReadFile("static/landing.html")
	if err != nil {
		t.Fatalf("read embedded landing.html: %v", err)
	}
	return string(b)
}

// faqFromJSONLD returns the question/answer pairs declared in the page's
// JSON-LD, and fails if the block is not valid JSON - a malformed block is
// silently ignored by crawlers, so nothing else would catch it.
func faqFromJSONLD(t *testing.T, html string) [][2]string {
	t.Helper()
	blocks := ldJSONRe.FindAllStringSubmatch(html, -1)
	if len(blocks) == 0 {
		t.Fatal("landing page has no application/ld+json block")
	}
	var out [][2]string
	for _, b := range blocks {
		var doc struct {
			Graph []struct {
				Type       string `json:"@type"`
				MainEntity []struct {
					Name           string `json:"name"`
					AcceptedAnswer struct {
						Text string `json:"text"`
					} `json:"acceptedAnswer"`
				} `json:"mainEntity"`
			} `json:"@graph"`
		}
		if err := json.Unmarshal([]byte(b[1]), &doc); err != nil {
			t.Fatalf("ld+json is not valid JSON: %v", err)
		}
		for _, node := range doc.Graph {
			if node.Type != "FAQPage" {
				continue
			}
			for _, q := range node.MainEntity {
				out = append(out, [2]string{q.Name, q.AcceptedAnswer.Text})
			}
		}
	}
	return out
}

// faqFromHTML returns the question/answer pairs a reader actually sees.
func faqFromHTML(t *testing.T, html string) [][2]string {
	t.Helper()
	var out [][2]string
	for _, m := range faqItemRe.FindAllStringSubmatch(html, -1) {
		out = append(out, [2]string{strings.TrimSpace(m[1]), strings.TrimSpace(m[2])})
	}
	return out
}

// TestReadModeCollapsesVerseAndPassage guards the collapse, and the bug that
// forced it.
//
// Verse and Passage were separate pills asking the same question with
// different parameter names. T49 gave both defaults, at which point Passage
// opened on the range MAT 1:1-1:1 - and a one-verse range IS a verse, so the
// two modes returned byte-identical results. A reader spotted it; no test
// did, because each mode worked perfectly in isolation.
//
// Two properties keep it collapsed:
//
//  1. There is one text-reading pill, not two.
//  2. Its range end has NO default. Blank means one verse, which is what a
//     verse lookup always was - and any default here immediately recreates
//     the "two names for one result" problem in a single mode.
func TestReadModeCollapsesVerseAndPassage(t *testing.T) {
	b, err := staticFiles.ReadFile("static/index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}
	html := string(b)

	for _, gone := range []string{`data-mode="verse"`, `data-mode="passage"`} {
		if strings.Contains(html, gone) {
			t.Errorf("%s is back - reading a verse and reading a range are one mode", gone)
		}
	}
	if !strings.Contains(html, `data-mode="read"`) {
		t.Error(`no data-mode="read" pill found`)
	}

	// The start of the reference keeps its defaults (T49: a fresh form must
	// submit), but the end of the range must not have one.
	for _, field := range []string{"chapter", "verse"} {
		tag := regexp.MustCompile(`<input[^>]*name="` + field + `"[^>]*>`).FindString(html)
		if !regexp.MustCompile(`value="\d+"`).MatchString(tag) {
			t.Errorf("input %q lost its default; a fresh form must submit without typing", field)
		}
	}
	for _, field := range []string{"end_chapter", "end_verse"} {
		tag := regexp.MustCompile(`<input[^>]*name="` + field + `"[^>]*>`).FindString(html)
		if tag == "" {
			t.Fatalf("no input found for %q", field)
		}
		if regexp.MustCompile(`value="\d+"`).MatchString(tag) {
			t.Errorf("input %q has a default (%s) - the range end must stay blank, or reading one verse and reading a range become the same request again",
				field, tag)
		}
	}
}

func TestLandingFAQStructuredDataMatchesVisibleCopy(t *testing.T) {
	html := landingHTML(t)
	structured := faqFromJSONLD(t, html)
	visible := faqFromHTML(t, html)

	if len(structured) == 0 {
		t.Fatal("no FAQPage questions found in JSON-LD")
	}
	if len(structured) != len(visible) {
		t.Fatalf("FAQ count: %d in JSON-LD, %d visible on the page - a question was added or removed in only one place",
			len(structured), len(visible))
	}
	for i := range structured {
		if structured[i][0] != visible[i][0] {
			t.Errorf("FAQ %d question:\n  JSON-LD: %q\n  visible: %q", i, structured[i][0], visible[i][0])
		}
		if structured[i][1] != visible[i][1] {
			t.Errorf("FAQ %d answer:\n  JSON-LD: %q\n  visible: %q", i, structured[i][1], visible[i][1])
		}
	}
}

// The licensing answer is the one users keep arriving with (T52), so pin
// that it stays answered and keeps naming the alternative rather than only
// saying no.
func TestLandingFAQAnswersTheCopyrightedTranslationQuestion(t *testing.T) {
	visible := faqFromHTML(t, landingHTML(t))
	var answer string
	for _, qa := range visible {
		if strings.Contains(qa[0], "ESV") {
			answer = qa[1]
			break
		}
	}
	if answer == "" {
		t.Fatal("no FAQ entry mentioning the ESV - T52 exists because users keep asking")
	}
	for _, want := range []string{"Berean Standard Bible", "public domain"} {
		if !strings.Contains(answer, want) {
			t.Errorf("the licensing answer does not mention %q; it should name the alternative, not only decline", want)
		}
	}
}
