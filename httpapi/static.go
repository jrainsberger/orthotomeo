package httpapi

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/jrainsberger/orthotomeo/version"
)

//go:embed static
var staticFiles embed.FS

// staticFS strips the "static/" embed prefix so /static/app.js on the wire
// maps to static/app.js on disk, not static/static/app.js.
var staticFS = mustSub(staticFiles, "static")

func mustSub(f embed.FS, dir string) fs.FS {
	sub, err := fs.Sub(f, dir)
	if err != nil {
		panic("httpapi: embedded static assets missing: " + err.Error())
	}
	return sub
}

func handleIndex(w http.ResponseWriter, r *http.Request) {
	serveVersionedPage(w, "index.html")
}

// versionPlaceholder is the token every served page substitutes for the
// running version. It is now for visible copy only - the footer, and the
// documented response envelope on /docs; cache-busting moved to
// assetsPlaceholder below, which keys on content instead.
//
// A placeholder rather than a hardcoded string in the HTML, because a version
// that has to be edited by hand in a second place is a version that
// eventually disagrees with the binary - the exact class of drift this whole
// mechanism exists to remove.
const versionPlaceholder = "{{VERSION}}"

// assetsPlaceholder is what the asset URLs use instead of the version.
//
// The version alone is the wrong cache key, and it failed twice in one day.
// Within a release the version does not move, so an edited stylesheet keeps
// the URL the old one was cached under: the served CSS is correct, the
// browser holds the previous file for up to an hour, and the page renders as
// a mix of new markup and old rules. That is a genuinely confusing bug -
// nothing is wrong on the server, and reloading normally does not fix it.
// It cost time on the confidence pills, then again on the mobile menu, where
// new <details> markup met CSS that had never heard of it and the menu
// appeared on desktop with a disclosure triangle.
//
// So the key is the content, not the release: any change to any embedded
// asset changes the fingerprint and therefore every asset URL. Coarser than
// per-file hashing - editing app.js re-fetches the CSS too - but the assets
// here total a few tens of KB, and the property worth having is that a
// changed file can never be served under an unchanged URL.
const assetsPlaceholder = "{{ASSETS}}"

// assetFingerprint is a short digest of every embedded static file, computed
// once at startup. Names are hashed alongside contents, and in sorted order,
// so the result is deterministic across builds and changes if a file is added
// or renamed as well as edited.
var assetFingerprint = computeAssetFingerprint()

func computeAssetFingerprint() string {
	var names []string
	err := fs.WalkDir(staticFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			names = append(names, p)
		}
		return nil
	})
	if err != nil {
		panic("httpapi: cannot walk embedded static assets: " + err.Error())
	}
	sort.Strings(names)

	h := sha256.New()
	for _, n := range names {
		b, err := fs.ReadFile(staticFS, n)
		if err != nil {
			panic("httpapi: cannot read embedded asset " + n + ": " + err.Error())
		}
		h.Write([]byte(path.Clean(n)))
		h.Write([]byte{0})
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// handleLanding serves the public front door at "/" - the project's own
// description, worked example, corpus list, and MCP connection details. The
// query tool lives at /app/ instead, so the two audiences are not forced
// through each other: someone who arrives at orthotomeo.app is reading, and
// someone at /app/ is working.
//
// The version is substituted at serve time rather than baked into the file,
// so the page always states the version actually running.
func handleLanding(w http.ResponseWriter, r *http.Request) {
	serveVersionedPage(w, "landing.html")
}

// handleDocs serves the API and MCP reference. Same version substitution as
// the landing: the documented response envelope shows the running version, so
// the example cannot drift from what the endpoints actually return.
func handleDocs(w http.ResponseWriter, r *http.Request) {
	serveVersionedPage(w, "docs.html")
}

func serveVersionedPage(w http.ResponseWriter, name string) {
	b, err := fs.ReadFile(staticFS, name)
	if err != nil {
		http.Error(w, name+" not embedded", http.StatusInternalServerError)
		return
	}
	// version.Version, not version.String(): a commit hash with a "-dirty"
	// suffix reads as a broken build. Every published surface - this page, the
	// API envelopes, the MCP tool results - reports the bare version;
	// version.Revision() stays available for local diagnosis.
	page := strings.ReplaceAll(string(b), versionPlaceholder, version.Version)
	page = strings.ReplaceAll(page, assetsPlaceholder, assetFingerprint)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(page))
}

// servePage writes one embedded HTML page. A missing file is a build error
// (the assets are compiled in), never a runtime condition a visitor can
// trigger, so it surfaces as a 500 rather than a 404.
func servePage(w http.ResponseWriter, name string) {
	b, err := fs.ReadFile(staticFS, name)
	if err != nil {
		http.Error(w, name+" not embedded", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(b)
}

// ---- caching for the routes that are static in practice ----
//
// /books, /favicon.ico, /robots.txt, /sitemap.xml and /llms.txt all return
// bytes fixed at compile time, and none of them carried a Cache-Control
// header. /books is the one that cost something: the UI fetches it on every
// page load for the book-field autocomplete, so every visit spent a round
// trip on the 66-book registry, which has not changed since the binary was
// linked.
//
// None of these URLs can carry a fingerprint - /robots.txt and /favicon.ico
// are fetched by name by clients this service does not control - so they get
// an ETag instead. A deploy changes the body, the ETag changes with it, and
// the worst case is one max-age window of staleness bounded by a conditional
// request that costs 304 bytes rather than a refetch.
//
// The bodies are hashed once at startup rather than per request: they are
// constants, and a handler that re-hashes its own output on every call is
// doing the work the header exists to avoid.
type cachedBody struct {
	body        []byte
	etag        string
	contentType string
	cacheHeader string
}

func newCachedBody(contentType, cacheHeader string, body []byte) *cachedBody {
	sum := sha256.Sum256(body)
	return &cachedBody{
		body:        body,
		etag:        `"` + hex.EncodeToString(sum[:])[:16] + `"`,
		contentType: contentType,
		cacheHeader: cacheHeader,
	}
}

// serve writes the body, or a 304 if the client already has it. Header order
// matters: Cache-Control and ETag must be set before the 304 return, because
// a 304 that omits them tells the client nothing about how long its copy
// stays good and it will revalidate again on the very next request.
func (c *cachedBody) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", c.cacheHeader)
	w.Header().Set("ETag", c.etag)
	if match := r.Header.Get("If-None-Match"); match != "" {
		for _, tag := range strings.Split(match, ",") {
			tag = strings.TrimSpace(tag)
			if tag == c.etag || tag == "*" {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	w.Header().Set("Content-Type", c.contentType)
	w.Write(c.body)
}

// An hour for the crawler files and the autocomplete data: long enough to
// remove essentially every repeat request inside a session, short enough that
// a deploy is picked up the same day without anyone having to think about it.
const shortLivedCache = "public, max-age=3600"

// The favicon is the one thing here that genuinely never changes, and it is
// requested on every cold page load by every browser.
const faviconCache = "public, max-age=86400"

// staticCacheControl lets a browser reuse an embedded asset for an hour
// without asking again. An hour removes nearly every repeat request within a
// session - the actual cost being addressed, since each one otherwise wakes
// the container - while a redeploy is still picked up promptly.
//
// Now that every asset URL carries a content fingerprint (assetsPlaceholder),
// a stale file can no longer be served under an unchanged URL, so this could
// safely go much longer. Left at an hour for now: raising it belongs with T45,
// which has to answer the same question for /books and /favicon.ico, and those
// have no URL anyone controls.
const staticCacheControl = "public, max-age=3600"

// immutableCacheControl is for URLs that carry a content fingerprint. Those
// can be cached indefinitely by definition: if the file changes, the URL
// changes, so the cached entry is never wrong - it is merely orphaned, and
// ages out on its own.
const immutableCacheControl = "public, max-age=31536000, immutable"

// cacheStatic sets the policy on the embedded asset routes. Without it every
// revisit issues a conditional request: cheap individually, but it is the
// single largest source of avoidable traffic once a UI is published.
//
// The two policies are chosen per request rather than per route, on whether
// the URL carries a ?v= fingerprint. This is not a detail worth skipping:
// every asset the pages themselves reference is fingerprinted and safe to
// pin for a year, but the same files are also reachable at their bare paths,
// and one of them matters - og:image must be an absolute URL with no query
// string, so /static/og-image.png is fetched unfingerprinted by every social
// crawler. Marking that immutable would freeze the social card for a year
// across every platform that cached it, with no way to push a correction.
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", immutableCacheControl)
		} else {
			w.Header().Set("Cache-Control", staticCacheControl)
		}
		next.ServeHTTP(w, r)
	})
}

// canonicalBase is the origin this service publishes itself under.
//
// Hardcoded rather than derived from the request's Host header, for two
// reasons. The Host header is client-supplied, so building absolute URLs from
// it lets anyone who can reach the service mint a sitemap advertising their
// own hostname. And the pages already declare this same origin in
// <link rel="canonical"> and og:url - a sitemap that disagreed with the
// canonical tag would be describing a different site than the pages claim to
// be. One constant, one answer.
//
// A deployment on another origin should change this alongside those tags.
const canonicalBase = "https://orthotomeo.app"

// sitemapXML lists the pages worth indexing. Exactly two, and it must stay
// consistent with robotsTxt: /app/ is deliberately absent because robots.txt
// disallows it, and a sitemap entry for a disallowed path is a contradiction
// a crawler resolves by trusting neither.
//
// No <lastmod>. It would have to come from the build, which changes on every
// deploy whether or not the page did, and a lastmod that cries wolf is worse
// than none - crawlers discount the signal once it stops correlating with
// real change. No <priority> or <changefreq> either: both are ignored by
// every major crawler and exist here only as noise.
const sitemapXML = `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url><loc>` + canonicalBase + `/</loc></url>
  <url><loc>` + canonicalBase + `/docs</loc></url>
</urlset>
`

var sitemapBody = newCachedBody("application/xml; charset=utf-8", shortLivedCache, []byte(sitemapXML))

func handleSitemap(w http.ResponseWriter, r *http.Request) { sitemapBody.serve(w, r) }

// llmsTxt describes the service to an assistant that has been pointed at the
// site but is not connected over MCP.
//
// It is a description, not an instruction set. The distinction matters here
// more than on most sites: this engine exists because a model's recall of
// scripture is unreliable, and a file that an assistant reads and treats as
// direction is exactly the shape of a prompt-injection vector. So it states
// what the service is and how to reach it, and leaves what to do about that
// to whoever is running the assistant.
//
// llms.txt is a proposed convention (llmstxt.org), not a standard, and
// nothing consumes it automatically today. It costs one route.
const llmsTxt = `# orthotomeo

> A read-only scripture-study engine over a cited biblical corpus. Answers are
> retrieved from published source files, not recalled - and a query returns
> every match or an explicit error, never a sample.

The corpus is a derived SQLite database built from openly licensed published
editions: the Greek New Testament and Hebrew Old Testament with morphology and
Strong's tagging, two Septuagint witnesses, Strong's lexicons, and several
public-domain English translations. Every row carries the edition it came
from, its locator inside that source, and its licence.

## What it is useful for

- Concordance work. Every occurrence of a lemma or Strong's number across the
  tagged corpus, complete or refused with an exact count.
- Morphology and lexicon lookups for a specific word in a specific verse.
- Reading one reference across several editions at once, including where a
  reference does not exist in an edition - absence is reported as data.
- Manuscript attestation, reported as neutral data rather than argued.

## Connect over MCP

` + canonicalBase + `/mcp

Twelve tools over the same engine as the HTTP API. Full reference below.

## HTTP API

Every endpoint is GET and returns JSON. There is no mutation surface.

- ` + canonicalBase + `/verse - one reference, one citation per edition
- ` + canonicalBase + `/passage - a contiguous single-book range
- ` + canonicalBase + `/concord - complete-or-fail concordance
- ` + canonicalBase + `/count - how many a query would match, before running it
- ` + canonicalBase + `/interlinear - a verse word by word
- ` + canonicalBase + `/define - lexicon entry for a Strong's number
- ` + canonicalBase + `/parse - morphology for one word
- ` + canonicalBase + `/attest - manuscript attestation for one word

## Reference

- Full API and MCP documentation: ` + canonicalBase + `/docs
- Web query tool: ` + canonicalBase + `/app/
- Source: https://github.com/jrainsberger/orthotomeo

## Limits

The public instance is rate limited per day. A query matching more than the
result cap is refused outright with the exact count rather than truncated -
completeness is the point, so a partial answer is treated as a failure.
`

// text/plain, not text/markdown: this is meant to be readable in a browser
// tab, and text/markdown prompts a download in most of them.
var llmsBody = newCachedBody("text/plain; charset=utf-8", shortLivedCache, []byte(llmsTxt))

func handleLLMs(w http.ResponseWriter, r *http.Request) { llmsBody.serve(w, r) }

// robotsTxt opens the prose pages and denies the query surface.
//
// This was a blanket "Disallow: /" while the deployment had no UI at all -
// correct then, wrong the moment there was a landing page and an API
// reference worth finding. Two things changed the answer:
//
//   - There is now content a search engine should hold. The landing page and
//     /docs are the only description of what this engine is; excluding them
//     means the project cannot be found by name.
//   - Social crawlers (LinkedIn, Slack, Facebook) check robots.txt before
//     fetching an og:image. A blanket disallow covers /static/og-image.png,
//     so every shared link renders a blank card - the failure is invisible
//     to whoever posted it.
//
// The original reasoning still holds for the query endpoints, and they stay
// closed for a stronger reason than budget: they are an infinite crawl
// space. /verse alone spans ~31,000 references times the editions, all
// reachable by query string, none of it text a search engine should be
// mirroring anyway. /app/ is excluded because it renders nothing without
// JavaScript - an indexed empty form is a worse result than no result, and
// the landing page is the entry point that should rank.
//
// Held as a constant rather than an embedded file so the route has no "not
// embedded" failure branch - a policy this small should not be able to 500.
//
// It is advisory only. A crawler that ignores robots.txt, and the
// vulnerability scanners that probe this host, are entirely unaffected -
// this is hygiene and load reduction, not a security control.
const robotsTxt = `User-agent: *

# Query endpoints: an unbounded crawl space, and not pages.
Disallow: /verse
Disallow: /passage
Disallow: /concord
Disallow: /parse
Disallow: /attest
Disallow: /interlinear
Disallow: /define
Disallow: /count
Disallow: /books
Disallow: /mcp

# The query tool renders client-side; the landing page describes it.
Disallow: /app/

# Everything else - /, /docs, /static/ - is open. /static/ matters:
# social crawlers check robots.txt before fetching the og:image.

Sitemap: ` + canonicalBase + `/sitemap.xml
`

// handleRobots serves robotsTxt at the conventional path. Registered on both
// the full UI Handler and the JSON-only APIHandler: the public deployment
// runs the latter, which is precisely the surface crawlers were reaching
// (observed live as GET /robots.txt 404).
var robotsBody = newCachedBody("text/plain; charset=utf-8", shortLivedCache, []byte(robotsTxt))

func handleRobots(w http.ResponseWriter, r *http.Request) { robotsBody.serve(w, r) }

// handleFavicon serves the same favicon.svg a page's own <link rel="icon">
// points at, at the conventional /favicon.ico path too - a browser requests
// that path directly regardless of any <link> tag, so without this route
// it 404s even though the icon itself is right there under /static/.
var faviconBody = newCachedBody("image/svg+xml", faviconCache, mustEmbedded("favicon.svg"))

func handleFavicon(w http.ResponseWriter, r *http.Request) { faviconBody.serve(w, r) }

// mustEmbedded reads a compiled-in asset at startup. A missing file is a build
// error, not a runtime one, so it panics here rather than degrading into a 500
// on a route that can never succeed.
func mustEmbedded(name string) []byte {
	b, err := fs.ReadFile(staticFS, name)
	if err != nil {
		panic("httpapi: embedded asset " + name + " missing: " + err.Error())
	}
	return b
}
