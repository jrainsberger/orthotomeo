package httpapi

import (
	"embed"
	"io/fs"
	"net/http"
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
// running version. It appears in visible copy (the footer) and, more
// importantly, in the asset URLs: /static/style.css?v=0.2.0.
//
// That query string is the cache-buster. The embedded assets are served with
// a one-hour max-age and their filenames are not content-hashed, so without
// it a returning visitor keeps last release's CSS and JS for up to an hour
// after a deploy - which for a redesign means a broken-looking page with no
// way for them to know why. Stamping the version into the URL makes a
// release change the URL, so the browser fetches the new file and the old
// one simply ages out.
//
// versionPlaceholder is the token in landing.html that handleLanding
// replaces with the running version. A placeholder rather than a hardcoded
// string in the HTML, because a version that has to be edited by hand in a
// second place is a version that eventually disagrees with the binary - the
// exact class of drift this whole mechanism exists to remove.
const versionPlaceholder = "{{VERSION}}"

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

// staticCacheControl lets a browser reuse an embedded asset for an hour
// without asking again. Deliberately modest: these filenames are not
// content-hashed, so a long max-age would strand visitors on stale JS/CSS
// after a deploy with no way to bust it. An hour removes nearly every repeat
// request within a session - which is the actual cost being addressed, since
// each one otherwise wakes the container - while a redeploy is still picked
// up promptly. Revisit only alongside content-hashed filenames.
const staticCacheControl = "public, max-age=3600"

// cacheStatic sets that policy on the embedded asset routes. Without it every
// revisit issues a conditional request: cheap individually, but it is the
// single largest source of avoidable traffic once a UI is published.
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", staticCacheControl)
		next.ServeHTTP(w, r)
	})
}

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
`

// handleRobots serves robotsTxt at the conventional path. Registered on both
// the full UI Handler and the JSON-only APIHandler: the public deployment
// runs the latter, which is precisely the surface crawlers were reaching
// (observed live as GET /robots.txt 404).
func handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(robotsTxt))
}

// handleFavicon serves the same favicon.svg a page's own <link rel="icon">
// points at, at the conventional /favicon.ico path too - a browser requests
// that path directly regardless of any <link> tag, so without this route
// it 404s even though the icon itself is right there under /static/.
func handleFavicon(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(staticFS, "favicon.svg")
	if err != nil {
		http.Error(w, "favicon.svg not embedded", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Write(b)
}
