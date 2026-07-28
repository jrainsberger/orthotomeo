package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/jrainsberger/orthotomeo/books"
	"github.com/jrainsberger/orthotomeo/engine"
	"github.com/jrainsberger/orthotomeo/httpapi"
	"github.com/jrainsberger/orthotomeo/sources"
	"github.com/jrainsberger/orthotomeo/store"
	"github.com/jrainsberger/orthotomeo/version"
)

// buildFixture mirrors the same real-shape fixture engine_test.go and
// mcp_test.go use: G0859/ἄφεσις at Mat.26.28, adjacent to εἰς, plus a
// lexicon row so /define and /interlinear have something real to resolve.
func buildFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatalf("build open: %v", err)
	}
	if err := store.ApplySchema(db); err != nil {
		t.Fatalf("schema: %v", err)
	}
	// Stamp the build info engine.Open now requires: it refuses a DB whose
	// engine version differs from the binary's, so a fixture must look like
	// one cmd/build produced.
	if err := store.StampBuildInfo(db, version.Version, "test"); err != nil {
		t.Fatalf("stamp build info: %v", err)
	}
	if _, err := sources.Seed(db); err != nil {
		t.Fatalf("seed sources: %v", err)
	}
	if _, _, err := books.Seed(db); err != nil {
		t.Fatalf("seed books: %v", err)
	}

	var matBook int64
	if err := db.QueryRow(`SELECT id FROM books WHERE code = 'MAT'`).Scan(&matBook); err != nil {
		t.Fatalf("book lookup: %v", err)
	}
	res, err := db.Exec(`INSERT INTO verses (versification, book_id, chapter, verse) VALUES ('canonical', ?, 26, 28)`, matBook)
	if err != nil {
		t.Fatalf("insert verse: %v", err)
	}
	verseID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("last insert id: %v", err)
	}

	insertWord := func(wordNo int, surface, lemma, dstrong, morphCode string) {
		if _, err := db.Exec(`
			INSERT INTO words (verse_id, source_id, word_no, surface, lemma, dstrong, morph_code, attestation, editions, source_locator)
			VALUES (?, (SELECT id FROM sources WHERE code = 'TAGNT'), ?, ?, ?, ?, ?, 'NKO', 'NA28+TR+Byz', ?)`,
			verseID, wordNo, surface, lemma, dstrong, morphCode, "Mat.26.28#"+strconv.Itoa(wordNo)); err != nil {
			t.Fatalf("insert word: %v", err)
		}
	}
	insertWord(1, "εἰς", "εἰς", "G1519", "PREP")
	insertWord(2, "ἄφεσιν", "ἄφεσις", "G0859", "N-ASF")

	if _, err := db.Exec(`
		INSERT INTO lexicon (dstrong, estrong, ustrong, language, lemma, translit, gloss, definition, def_license)
		VALUES ('G0859', 'G0859', 'G0859', 'grc', 'ἄφεσις', 'aphesis', 'forgiveness', 'release, pardon', 'Abbott-Smith PD')`); err != nil {
		t.Fatalf("seed lexicon: %v", err)
	}

	if _, err := db.Exec(`
		INSERT INTO verse_text (verse_id, source_id, native_ref, text)
		VALUES (?, (SELECT id FROM sources WHERE code = 'KJV'), 'Mat.26.28', 'blood of the new testament')`, verseID); err != nil {
		t.Fatalf("insert verse_text: %v", err)
	}

	// A second canonical verse with KJV text but deliberately NO TAGNT words
	// (T50). This makes the fixture exercise both navigation scopes at once:
	// /verse can step 26:28 -> 26:29 on the canonical spine, while
	// /interlinear over TAGNT has nowhere to go from 26:28, because the only
	// later verse carries no words in that corpus. Adding no words also
	// leaves every concordance and count assertion in this file untouched.
	res, err = db.Exec(`INSERT INTO verses (versification, book_id, chapter, verse) VALUES ('canonical', ?, 26, 29)`, matBook)
	if err != nil {
		t.Fatalf("insert neighbour verse: %v", err)
	}
	nextVerseID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("last insert id: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO verse_text (verse_id, source_id, native_ref, text)
		VALUES (?, (SELECT id FROM sources WHERE code = 'KJV'), 'Mat.26.29', 'I will not drink henceforth of this fruit of the vine')`, nextVerseID); err != nil {
		t.Fatalf("insert neighbour verse_text: %v", err)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("close build handle: %v", err)
	}
	return path
}

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	t.Cleanup(func() { e.Close() })
	ts := httptest.NewServer(httpapi.New(e).Handler())
	t.Cleanup(ts.Close)
	return ts
}

func getJSON(t *testing.T, ts *httptest.Server, path string, out any) *http.Response {
	t.Helper()
	res, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return res
}

func TestVerseEndpoint(t *testing.T) {
	ts := newTestServer(t)
	var body struct {
		Citations []struct {
			Text string `json:"text"`
		} `json:"citations"`
	}
	res := getJSON(t, ts, "/verse?book=MAT&chapter=26&verse=28&editions=KJV", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if len(body.Citations) != 1 || body.Citations[0].Text != "blood of the new testament" {
		t.Errorf("citations = %+v, want the seeded KJV text", body.Citations)
	}
}

// navBody is the T50 navigation envelope. Pointers, so the test can tell
// "no neighbour" from "zero" - which is the whole contract: absent means
// there is genuinely nothing there.
type navBody struct {
	Prev *struct {
		Book    string `json:"book"`
		Chapter int    `json:"chapter"`
		Verse   int    `json:"verse"`
	} `json:"prev_ref"`
	Next *struct {
		Book    string `json:"book"`
		Chapter int    `json:"chapter"`
		Verse   int    `json:"verse"`
	} `json:"next_ref"`
}

// TestVerseEndpointReportsCanonicalNeighbours is T50 on the verse-text side.
// The fixture holds MAT 26:28 and 26:29 and nothing else, so 26:28 is both
// the first verse on this spine (no prev) and has a real next.
func TestVerseEndpointReportsCanonicalNeighbours(t *testing.T) {
	ts := newTestServer(t)
	var body navBody
	res := getJSON(t, ts, "/verse?book=MAT&chapter=26&verse=28&editions=KJV", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if body.Prev != nil {
		t.Errorf("prev_ref = %+v, want it absent - 26:28 is the first verse on this spine", body.Prev)
	}
	if body.Next == nil {
		t.Fatal("next_ref absent, want MAT 26:29")
	}
	if body.Next.Book != "MAT" || body.Next.Chapter != 26 || body.Next.Verse != 29 {
		t.Errorf("next_ref = %+v, want MAT 26:29", body.Next)
	}
}

// TestVerseEndpointOmitsNeighbourAtTheEnd pins that the far edge reports
// absence rather than echoing itself back, which would loop a reader.
func TestVerseEndpointOmitsNeighbourAtTheEnd(t *testing.T) {
	ts := newTestServer(t)
	var body navBody
	getJSON(t, ts, "/verse?book=MAT&chapter=26&verse=29&editions=KJV", &body)
	if body.Next != nil {
		t.Errorf("next_ref = %+v, want it absent at the last verse", body.Next)
	}
	if body.Prev == nil || body.Prev.Verse != 28 {
		t.Errorf("prev_ref = %+v, want MAT 26:28", body.Prev)
	}
}

// TestInterlinearNeighboursAreScopedToTheCorpus is the reason navigation is
// answered by the engine rather than computed by a client. MAT 26:29 exists
// canonically - /verse steps to it happily - but carries no TAGNT words, so
// a word-by-word reader has nowhere to go. A client doing arithmetic over
// chapter lengths would offer a Next that lands on an empty result.
func TestInterlinearNeighboursAreScopedToTheCorpus(t *testing.T) {
	ts := newTestServer(t)
	var body navBody
	res := getJSON(t, ts, "/interlinear?book=MAT&chapter=26&verse=28&corpus=TAGNT", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if body.Next != nil {
		t.Errorf("next_ref = %+v, want it absent - MAT 26:29 has no TAGNT words, so it is the corpus edge", body.Next)
	}

	// Same reference, canonical scope: the neighbour IS there. Asserting
	// both in one place is what proves the scoping is real and not just a
	// query that happens to return nothing.
	var canonical navBody
	getJSON(t, ts, "/verse?book=MAT&chapter=26&verse=28&editions=KJV", &canonical)
	if canonical.Next == nil {
		t.Error("canonical next_ref absent - the two scopes should disagree here, and that disagreement is the feature")
	}
}

// TestVerseEndpointBookNameVariants covers the reported bug: "LUK" (the
// USFM code) resolved but "LUKE"/"Luke"/"luke" (the full English name, any
// case) did not, because queryRef passed the raw query param straight
// through without going through books.ResolveCode.
func TestVerseEndpointBookNameVariants(t *testing.T) {
	ts := newTestServer(t)
	for _, book := range []string{"MAT", "mat", "Mat", "Matthew", "MATTHEW", "matthew"} {
		t.Run(book, func(t *testing.T) {
			var body struct {
				Citations []struct {
					Text string `json:"text"`
				} `json:"citations"`
			}
			res := getJSON(t, ts, "/verse?book="+book+"&chapter=26&verse=28&editions=KJV", &body)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", res.StatusCode)
			}
			if len(body.Citations) != 1 || body.Citations[0].Text != "blood of the new testament" {
				t.Errorf("citations = %+v, want the seeded KJV text", body.Citations)
			}
		})
	}
}

// TestVerseEndpointEditionsFailLoudly is the regression test for the reported
// request: GET /verse?book=John&chapter=1&verse=1&editions=kjv returned HTTP
// 200 with "citations": null. Three different mistakes all produced that same
// silence - a wrong-case code, an unknown code, and no editions at all - which
// on an engine whose contract is complete-or-fail is the worst possible
// answer: indistinguishable from "this verse has no text in that edition".
func TestVerseEndpointEditionsFailLoudly(t *testing.T) {
	ts := newTestServer(t)
	base := "/verse?book=MAT&chapter=26&verse=28"

	t.Run("lower-case code resolves", func(t *testing.T) {
		var body struct {
			Citations []struct {
				Edition string `json:"edition"`
			} `json:"citations"`
		}
		res := getJSON(t, ts, base+"&editions=kjv", &body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", res.StatusCode)
		}
		if len(body.Citations) != 1 || body.Citations[0].Edition != "KJV" {
			t.Errorf("citations = %+v, want one KJV citation - book names already resolve case-insensitively, editions must too", body.Citations)
		}
	})

	for _, tc := range []struct {
		name  string
		query string
	}{
		{"unknown code", base + "&editions=NOT-A-REAL-EDITION"},
		{"no editions at all", base},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := http.Get(ts.URL + tc.query)
			if err != nil {
				t.Fatalf("GET: %v", err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 - an empty 200 cannot be told apart from a genuinely empty result", res.StatusCode)
			}
			b, _ := io.ReadAll(res.Body)
			// The error has to name the valid editions, or the caller is
			// left guessing at exactly the moment they got it wrong.
			if !strings.Contains(string(b), "KJV") {
				t.Errorf("error body %q does not name the valid editions", b)
			}
		})
	}
}

func TestVerseEndpointUnknownBook(t *testing.T) {
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/verse?book=NoSuchBook&chapter=1&verse=1&editions=KJV")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
}

func TestPassageEndpoint(t *testing.T) {
	ts := newTestServer(t)
	var body struct {
		Citations []any `json:"citations"`
	}
	res := getJSON(t, ts, "/passage?book=MAT&start_chapter=26&start_verse=28&end_chapter=26&end_verse=28&editions=KJV", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if len(body.Citations) != 1 {
		t.Errorf("citations = %d, want 1", len(body.Citations))
	}
}

func TestConcordEndpointByQuery(t *testing.T) {
	ts := newTestServer(t)
	var body struct {
		Citations []struct {
			DStrong string `json:"dstrong"`
		} `json:"citations"`
		Sources map[string]struct {
			File string `json:"file"`
		} `json:"sources"`
	}
	res := getJSON(t, ts, "/concord?query=G0859&corpus=TAGNT", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if len(body.Citations) != 1 || body.Citations[0].DStrong != "G0859" {
		t.Errorf("citations = %+v, want one G0859 row", body.Citations)
	}
	if body.Sources["TAGNT"].File == "" {
		t.Error("Sources[TAGNT].File is empty, want it populated (T31)")
	}
}

func TestConcordEndpointByPhrase(t *testing.T) {
	ts := newTestServer(t)
	var body struct {
		Citations []struct {
			Text string `json:"text"`
		} `json:"citations"`
	}
	res := getJSON(t, ts, "/concord?phrase=εἰς,ἄφεσις&corpus=TAGNT&window=0", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if len(body.Citations) != 1 || body.Citations[0].Text != "εἰς ἄφεσιν" {
		t.Errorf("citations = %+v, want the verbatim two-word span", body.Citations)
	}
}

func TestParseEndpoint(t *testing.T) {
	ts := newTestServer(t)
	var body struct {
		Citations []struct {
			DStrong string `json:"dstrong"`
			Grammar string `json:"grammar"`
		} `json:"citations"`
	}
	res := getJSON(t, ts, "/parse?book=MAT&chapter=26&verse=28&word=2&corpus=TAGNT", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if len(body.Citations) != 1 || body.Citations[0].DStrong != "G0859" {
		t.Errorf("citations = %+v, want G0859", body.Citations)
	}
}

func TestAttestEndpoint(t *testing.T) {
	ts := newTestServer(t)
	var body struct {
		Citations []struct {
			Attestation string `json:"attestation"`
		} `json:"citations"`
	}
	res := getJSON(t, ts, "/attest?book=MAT&chapter=26&verse=28&corpus=TAGNT", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if len(body.Citations) != 2 || body.Citations[0].Attestation != "NKO" {
		t.Errorf("citations = %+v, want 2 rows with Type=NKO", body.Citations)
	}
}

func TestInterlinearEndpoint(t *testing.T) {
	ts := newTestServer(t)
	var body struct {
		Words []struct {
			DStrong string `json:"dstrong"`
			Gloss   string `json:"gloss"`
		} `json:"words"`
	}
	res := getJSON(t, ts, "/interlinear?book=MAT&chapter=26&verse=28&corpus=TAGNT", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var saw bool
	for _, w := range body.Words {
		if w.DStrong == "G0859" {
			saw = true
			if w.Gloss != "forgiveness" {
				t.Errorf("gloss = %q, want forgiveness", w.Gloss)
			}
		}
	}
	if !saw {
		t.Fatal("G0859 word missing from interlinear response")
	}
}

func TestDefineEndpoint(t *testing.T) {
	ts := newTestServer(t)
	var body struct {
		Gloss      string  `json:"gloss"`
		Definition *string `json:"definition"`
	}
	res := getJSON(t, ts, "/define?dstrong=G0859", &body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if body.Gloss != "forgiveness" {
		t.Errorf("gloss = %q, want forgiveness", body.Gloss)
	}
	if body.Definition == nil {
		t.Error("Definition = nil, want the Greek definition populated")
	}
}

func TestDefineEndpointUnknownDStrongIs404(t *testing.T) {
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/define?dstrong=G9999999")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", res.StatusCode)
	}
}

// TestBooksEndpoint is the direct test for the book-field autocomplete's
// data source: the real 66-book canonical registry (books.Registry(),
// backed by the same books.json every loader treats as ground truth), not
// a hand-typed list that could drift from it.
func TestBooksEndpoint(t *testing.T) {
	ts := newTestServer(t)
	var list []struct {
		Order int    `json:"order"`
		Code  string `json:"code"`
		Name  string `json:"name"`
	}
	res := getJSON(t, ts, "/books", &list)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if len(list) != 66 {
		t.Fatalf("books = %d, want 66 (the canonical Protestant registry)", len(list))
	}
	if list[0].Code != "GEN" || list[0].Name != "Genesis" || list[0].Order != 1 {
		t.Errorf("list[0] = %+v, want Genesis first (order 1)", list[0])
	}
}

func TestMissingRequiredParamIs400(t *testing.T) {
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/parse?book=MAT&chapter=26&verse=28") // corpus missing
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
}

// TestOnlyGETIsAllowed is the GET-only security requirement: every API
// route is registered as "GET /path" (Go 1.22+ ServeMux method-prefixed
// patterns), so the mux itself rejects any other method with 405 - there is
// no handler code path that could ever mutate anything.
func TestOnlyGETIsAllowed(t *testing.T) {
	ts := newTestServer(t)
	for _, path := range []string{"/verse", "/passage", "/concord", "/parse", "/attest", "/interlinear", "/define", "/books"} {
		res, err := http.Post(ts.URL+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST %s status = %d, want 405", path, res.StatusCode)
		}
	}
}

// TestIndexServesHTML pins the two-surface split: "/" is the landing page
// (reading about the project) and "/app/" is the query tool (using it). Both
// must serve HTML, and each must serve its OWN page - a regression that
// pointed both at the same file would still pass a status-and-content-type
// check, so each is identified by a string only it contains.
func TestIndexServesHTML(t *testing.T) {
	ts := newTestServer(t)
	cases := []struct {
		name, path, wantSubstring string
	}{
		{"landing at root", "/", "Cutting straight the word of truth"},
		{"query tool at /app/", "/app/", `id="search"`},
		{"api reference at /docs", "/docs", "API and MCP tools"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := http.Get(ts.URL + tc.path)
			if err != nil {
				t.Fatalf("GET %s: %v", tc.path, err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", tc.path, res.StatusCode)
			}
			if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("Content-Type = %q, want text/html", ct)
			}
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if !strings.Contains(string(body), tc.wantSubstring) {
				t.Errorf("GET %s body does not contain %q - is it serving the other page?", tc.path, tc.wantSubstring)
			}
		})
	}
}

// TestLandingSocialCardResolves guards the og:image, which fails silently in
// the worst way: nothing on the site looks wrong, and the breakage only shows
// up as an empty preview card once a link is already shared. So assert both
// halves - the page declares an image, and that exact URL's path is served.
func TestLandingSocialCardResolves(t *testing.T) {
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	m := regexp.MustCompile(`<meta property="og:image" content="([^"]+)"`).FindStringSubmatch(string(body))
	if m == nil {
		t.Fatal("landing page declares no og:image - shared links will render a blank card")
	}
	u, err := url.Parse(m[1])
	if err != nil {
		t.Fatalf("og:image is not a URL: %v", err)
	}

	imgRes, err := http.Get(ts.URL + u.Path)
	if err != nil {
		t.Fatalf("GET %s: %v", u.Path, err)
	}
	defer imgRes.Body.Close()
	if imgRes.StatusCode != http.StatusOK {
		t.Fatalf("og:image %s status = %d, want 200 - the declared card image is not served", u.Path, imgRes.StatusCode)
	}
	if ct := imgRes.Header.Get("Content-Type"); !strings.HasPrefix(ct, "image/") {
		t.Errorf("og:image Content-Type = %q, want an image type", ct)
	}
}

// TestAssetURLsAreVersioned guards the weaker half of the cache-buster: that
// every .css/.js reference carries a ?v= at all. What that key IS - a content
// fingerprint, not the release version - is asserted by
// TestAssetURLsAreContentFingerprinted below, which subsumes this one. Kept
// as the cheap structural check; fold it in if it ever gets in the way.
func TestAssetURLsAreVersioned(t *testing.T) {
	ts := newTestServer(t)
	for _, path := range []string{"/", "/app/", "/docs"} {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		page := string(body)
		if strings.Contains(page, versionPlaceholderForTest) {
			t.Errorf("GET %s still contains an unsubstituted version placeholder", path)
		}
		// Every local asset reference must carry a version query string.
		for _, m := range regexp.MustCompile(`(?:href|src)="(/static/[^"]+)"`).FindAllStringSubmatch(page, -1) {
			ref := m[1]
			if strings.HasSuffix(ref, ".css") || strings.HasSuffix(ref, ".js") {
				t.Errorf("GET %s references %s with no ?v= cache-buster - a returning visitor will keep the previous release's copy", path, ref)
			}
		}
	}
}

const versionPlaceholderForTest = "{{VERSION}}"

// TestLandingLinksToApp guards the one link that makes the two-surface split
// navigable: if the landing's call to action drifts away from /app/, the
// front door stops opening onto the tool.
func TestLandingLinksToApp(t *testing.T) {
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if !strings.Contains(string(body), `href="/app/"`) {
		t.Error(`landing page has no href="/app/" - the query tool is unreachable from the front door`)
	}
}

func TestStaticAssetsServed(t *testing.T) {
	ts := newTestServer(t)
	for _, path := range []string{"/static/app.js", "/static/style.css", "/static/favicon.svg"} {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", path, res.StatusCode)
		}
	}
}

// Embedded assets never change between deploys, so every revisit
// re-requesting them is pure waste - and on the cloud instance each one wakes
// the container. A max-age removes them entirely within a session.
func TestStaticAssetsCarryCacheControl(t *testing.T) {
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/static/app.js")
	if err != nil {
		t.Fatalf("GET /static/app.js: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "max-age=") {
		t.Errorf("Cache-Control = %q, want a max-age directive", cc)
	}
}

// TestFaviconIcoServed is the regression test for the exact gap seen live
// in Cloud Logging (GET /favicon.ico 404) - a browser requests this path
// directly regardless of any <link rel="icon"> tag, so the icon being
// reachable at /static/favicon.svg alone isn't enough.
func TestFaviconIcoServed(t *testing.T) {
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/favicon.ico")
	if err != nil {
		t.Fatalf("GET /favicon.ico: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("Content-Type = %q, want image/svg+xml", ct)
	}
}

// TestRobotsTxtPolicy is the regression test for the live gap
// (GET /robots.txt 404, seen in Cloud Logging). It has to hold on BOTH
// handlers: the public deployment serves APIHandler, which is exactly the
// surface crawlers reach, so covering only the UI Handler would test the one
// case that does not matter.
func TestRobotsTxtPolicy(t *testing.T) {
	cases := []struct {
		name   string
		server func(*testing.T) *httptest.Server
	}{
		{name: "full UI handler", server: newTestServer},
		{name: "JSON-only APIHandler", server: newAPITestServer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := tc.server(t)
			res, err := http.Get(ts.URL + "/robots.txt")
			if err != nil {
				t.Fatalf("GET /robots.txt: %v", err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", res.StatusCode)
			}
			if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
				t.Errorf("Content-Type = %q, want text/plain", ct)
			}
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			assertRobotsPolicy(t, string(body))
		})
	}
}

// TestAssetURLsAreContentFingerprinted guards the cache-busting scheme.
//
// This is a regression test for a bug that landed twice in one day: asset URLs
// were keyed on the release version, which does not move while the CSS is
// being edited, so the browser kept serving the previous stylesheet against
// freshly changed markup. Nothing looks wrong server-side, which is what makes
// it expensive - the second occurrence presented as a mobile menu appearing on
// desktop with a disclosure triangle, because new <details> markup met CSS
// that had never heard of it.
//
// Two properties matter and both are asserted: every asset URL carries a
// fingerprint, and that fingerprint is NOT the version (which is what made the
// old scheme silently wrong within a release).
func TestAssetURLsAreContentFingerprinted(t *testing.T) {
	assetRe := regexp.MustCompile(`(?:href|src)="(/static/[^"?]+)\?v=([^"]*)"`)
	for _, page := range []string{"/", "/app/", "/docs"} {
		t.Run(page, func(t *testing.T) {
			ts := newTestServer(t)
			res, err := http.Get(ts.URL + page)
			if err != nil {
				t.Fatalf("GET %s: %v", page, err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatalf("read %s: %v", page, err)
			}
			html := string(body)
			if strings.Contains(html, "{{") {
				t.Errorf("%s served with an unsubstituted placeholder", page)
			}

			matches := assetRe.FindAllStringSubmatch(html, -1)
			if len(matches) == 0 {
				t.Fatalf("%s references no versioned /static/ asset", page)
			}
			for _, m := range matches {
				assetPath, key := m[1], m[2]
				if key == version.Version {
					t.Errorf("%s is keyed on the version - it will not change when the file does", assetPath)
				}
				if len(key) != 12 {
					t.Errorf("%s?v=%q is not a 12-char fingerprint", assetPath, key)
				}
				// The URL in the page must actually resolve, or the
				// cache-busting is busting the asset itself.
				ares, err := http.Get(ts.URL + assetPath + "?v=" + key)
				if err != nil {
					t.Fatalf("GET %s: %v", assetPath, err)
				}
				ares.Body.Close()
				if ares.StatusCode != http.StatusOK {
					t.Errorf("%s = %d, want 200", assetPath, ares.StatusCode)
				}
			}
		})
	}
}

// TestSitemapAgreesWithRobots is the guard that matters for these two files.
//
// They are separate constants describing the same policy, so they can disagree
// - and the disagreement is silent. A sitemap that advertises a path
// robots.txt disallows is a contradiction a crawler resolves by trusting
// neither file, which is worse than having shipped no sitemap at all. /app/ is
// the live example: it is in the nav, it is a real page, and it must NOT be in
// the sitemap because it renders nothing without JavaScript and robots.txt
// excludes it for that reason.
func TestSitemapAgreesWithRobots(t *testing.T) {
	ts := newTestServer(t)

	get := func(path string) string {
		t.Helper()
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, res.StatusCode)
		}
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(b)
	}

	sitemap, robots := get("/sitemap.xml"), get("/robots.txt")

	var denied []string
	for _, line := range strings.Split(robots, "\n") {
		if rule, ok := strings.CutPrefix(strings.TrimSpace(line), "Disallow:"); ok {
			if r := strings.TrimSpace(rule); r != "" {
				denied = append(denied, r)
			}
		}
	}

	locs := regexp.MustCompile(`<loc>([^<]+)</loc>`).FindAllStringSubmatch(sitemap, -1)
	if len(locs) == 0 {
		t.Fatal("sitemap lists no URLs")
	}
	for _, m := range locs {
		loc := m[1]
		u, err := url.Parse(loc)
		if err != nil {
			t.Errorf("sitemap <loc>%s</loc> is not a URL: %v", loc, err)
			continue
		}
		// Absolute URLs are required by the sitemap protocol; a relative one
		// is silently dropped by crawlers.
		if u.Scheme == "" || u.Host == "" {
			t.Errorf("sitemap <loc>%s</loc> is not absolute", loc)
		}
		for _, rule := range denied {
			if strings.HasPrefix(u.Path, rule) {
				t.Errorf("sitemap advertises %s but robots.txt disallows %s - a crawler trusts neither file", loc, rule)
			}
		}
	}

	// The other half: robots.txt has to say where the sitemap is, or nothing
	// finds it except by guessing the conventional path.
	if !strings.Contains(robots, "Sitemap:") {
		t.Error("robots.txt does not point at the sitemap")
	}
}

// TestLLMsTxtServed checks the route exists and is served as readable text
// rather than as a download.
func TestLLMsTxtServed(t *testing.T) {
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/llms.txt")
	if err != nil {
		t.Fatalf("GET /llms.txt: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain", ct)
	}
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	// The MCP endpoint is the one thing an assistant reading this file needs
	// to be able to act on.
	if !strings.Contains(string(b), "/mcp") {
		t.Error("llms.txt does not name the MCP endpoint")
	}
}

// TestStaticInPracticeRoutesAreCacheable covers the routes that return bytes
// fixed at compile time but carry no fingerprint in their URL. Before this
// they sent no Cache-Control at all, and /books - which the UI fetches on
// every single page load for the book autocomplete - was refetched every
// visit.
//
// The ETag is the half worth testing rather than assuming: without a correct
// conditional response the header is decoration, and the client pays for a
// full body every time anyway.
func TestStaticInPracticeRoutesAreCacheable(t *testing.T) {
	ts := newTestServer(t)
	for _, path := range []string{"/books", "/favicon.ico", "/robots.txt", "/sitemap.xml", "/llms.txt"} {
		t.Run(path, func(t *testing.T) {
			res, err := http.Get(ts.URL + path)
			if err != nil {
				t.Fatalf("GET %s: %v", path, err)
			}
			res.Body.Close()
			if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "max-age=") {
				t.Errorf("Cache-Control = %q, want a max-age", cc)
			}
			etag := res.Header.Get("ETag")
			if etag == "" {
				t.Fatal("no ETag - nothing to revalidate against")
			}

			req, err := http.NewRequest("GET", ts.URL+path, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("If-None-Match", etag)
			cond, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("conditional GET %s: %v", path, err)
			}
			defer cond.Body.Close()
			if cond.StatusCode != http.StatusNotModified {
				t.Errorf("conditional GET = %d, want 304", cond.StatusCode)
			}
			// A 304 that drops these tells the client nothing about how long
			// its copy is good for, so it revalidates again immediately.
			if cond.Header.Get("Cache-Control") == "" || cond.Header.Get("ETag") == "" {
				t.Error("304 omits Cache-Control or ETag")
			}
		})
	}
}

// TestFingerprintedAssetsAreImmutableButBareOnesAreNot pins the distinction
// the /static/ policy turns on.
//
// The trap being guarded is og:image. It must be an absolute URL with no
// query string, so /static/og-image.png is fetched WITHOUT a fingerprint by
// every social crawler. Marking it immutable would freeze the social card for
// a year on every platform that cached it, with no way to push a correction -
// which is exactly the kind of thing nobody discovers until they need to fix
// a card.
func TestFingerprintedAssetsAreImmutableButBareOnesAreNot(t *testing.T) {
	ts := newTestServer(t)

	cacheHeader := func(path string) string {
		t.Helper()
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		res.Body.Close()
		return res.Header.Get("Cache-Control")
	}

	if cc := cacheHeader("/static/style.css?v=abcdef123456"); !strings.Contains(cc, "immutable") {
		t.Errorf("fingerprinted asset: Cache-Control = %q, want immutable", cc)
	}
	if cc := cacheHeader("/static/og-image.png"); strings.Contains(cc, "immutable") {
		t.Errorf("bare asset: Cache-Control = %q, must not be immutable - og:image is fetched without a fingerprint", cc)
	}
}

// assertRobotsPolicy checks the policy in both directions, because each
// direction has its own real failure.
//
// Denied: the query endpoints are an unbounded crawl space (every reference
// times every edition, reachable by query string). A new engine route that
// is not listed here is crawlable the day it ships.
//
// Allowed: this is the direction that actually broke. While the deployment
// had no UI, robots.txt was "Disallow: /", which also covers
// /static/og-image.png - and LinkedIn, Slack and Facebook consult robots.txt
// before fetching an og:image, so every shared link would have rendered a
// blank card with nothing to indicate why. Asserting that /, /docs and
// /static/ stay crawlable keeps a future tightening from silently taking the
// social cards and the search listing with it.
func assertRobotsPolicy(t *testing.T, body string) {
	t.Helper()

	if !strings.Contains(body, "User-agent: *") {
		t.Fatalf("robots.txt has no User-agent group:\n%s", body)
	}

	var denied []string
	for _, line := range strings.Split(body, "\n") {
		if rule, ok := strings.CutPrefix(strings.TrimSpace(line), "Disallow:"); ok {
			denied = append(denied, strings.TrimSpace(rule))
		}
	}
	blocked := func(path string) bool {
		for _, rule := range denied {
			if rule != "" && strings.HasPrefix(path, rule) {
				return true
			}
		}
		return false
	}

	// Keep in sync with httpapi.registerAPIRoutes.
	for _, path := range []string{
		"/verse", "/passage", "/concord", "/parse",
		"/attest", "/interlinear", "/define", "/count", "/books",
	} {
		if !blocked(path) {
			t.Errorf("%s is crawlable - query endpoints are an unbounded crawl space", path)
		}
	}
	for _, path := range []string{"/", "/docs", "/static/og-image.png", "/static/style.css"} {
		if blocked(path) {
			t.Errorf("%s is blocked - the prose pages and the og:image must stay crawlable", path)
		}
	}
}

func newAPITestServer(t *testing.T) *httptest.Server {
	t.Helper()
	e, err := engine.Open(buildFixture(t))
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	t.Cleanup(func() { e.Close() })
	ts := httptest.NewServer(httpapi.New(e).APIHandler())
	t.Cleanup(ts.Close)
	return ts
}

// TestAPIHandlerExcludesUI is the acceptance criterion for a deployment
// that wants the JSON API reachable without also publishing the reading-
// view UI (see cmd/orthotomeo-web-cloud, where the UI is deliberately
// disabled while it's still under active, unreleased development) - the
// index page and every /static/ asset must 404, while a real JSON endpoint
// still works.
func TestAPIHandlerExcludesUI(t *testing.T) {
	ts := newAPITestServer(t)
	for _, path := range []string{"/", "/static/app.js", "/static/style.css", "/static/favicon.svg", "/favicon.ico"} {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404 (UI must not be reachable via APIHandler)", path, res.StatusCode)
		}
	}

	res, err := http.Get(ts.URL + "/books")
	if err != nil {
		t.Fatalf("GET /books: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("GET /books status = %d, want 200 (JSON API must still work)", res.StatusCode)
	}
}
