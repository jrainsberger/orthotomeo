// Package httpapi is the browser-facing seam (T27): read-only GET endpoints
// over engine.Engine, plus the static reading-view UI served from the same
// binary. It exists because the browser renders polytonic Greek and RTL
// Hebrew correctly for free - the reason this transport beats a native-
// toolkit renderer for this corpus.
//
// Security posture (dual mindset, baked into the ticket, not bolted on):
//   - GET-only. There is no mutation surface at all - every handler reads
//     through engine, never touches SQL directly (Concord spec invariant #2).
//   - Loopback-only by convention: Serve's caller is responsible for binding
//     127.0.0.1, never 0.0.0.0 (see cmd/orthotomeo-web) - this package itself
//     has no network-binding code, so there's nothing here to misconfigure,
//     but the assumption is documented at every layer that does bind.
//   - A distributed build serves only sources.shippable=1 text: shippable()
//     filters/validates every edition or corpus code a request names against
//     the live sources.Registry() before it ever reaches engine, so a
//     non-shippable edition (e.g. a future user-fetched Rahlfs LXX, T23)
//     never appears in a served response even if a caller asks for it by name.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/jrainsberger/orthotomeo/engine"
	"github.com/jrainsberger/orthotomeo/interlinear"
	"github.com/jrainsberger/orthotomeo/lexicon"
	"github.com/jrainsberger/orthotomeo/retriever"
	"github.com/jrainsberger/orthotomeo/version"
)

// Server wraps the one engine.Engine every handler delegates through - no
// handler ever imports database/sql or builds SQL itself.
type Server struct {
	e *engine.Engine
}

// New wraps e. The caller owns e's lifecycle (Open/Close) - Server never
// closes it.
func New(e *engine.Engine) *Server {
	return &Server{e: e}
}

// registerAPIRoutes adds every JSON endpoint (no UI routes) plus the crawler
// policy to mux - the part Handler and APIHandler both need, factored out so
// the two can never drift apart on which routes exist. robots.txt lives here
// rather than beside the UI routes so that BOTH surfaces carry a policy. The
// public deployment serves Handler today, but a UI-less deployment is still
// reachable and still gets crawled, and the query endpoints it exposes are
// the ones most worth keeping crawlers out of.
func (s *Server) registerAPIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /robots.txt", handleRobots)
	mux.HandleFunc("GET /verse", s.handleVerse)
	mux.HandleFunc("GET /passage", s.handlePassage)
	mux.HandleFunc("GET /concord", s.handleConcord)
	mux.HandleFunc("GET /parse", s.handleParse)
	mux.HandleFunc("GET /attest", s.handleAttest)
	mux.HandleFunc("GET /interlinear", s.handleInterlinear)
	mux.HandleFunc("GET /define", s.handleDefine)
	mux.HandleFunc("GET /count", s.handleCount)
	mux.HandleFunc("GET /books", handleBooks)
}

// Handler returns the routed http.Handler: the API endpoints under their own
// paths, the embedded assets under /static/, the public landing page at "/",
// and the query tool at "/app/".
//
// The split is deliberate and identical in every deployment. "/" is for
// reading about the project; "/app/" is for using it. Keeping one routing
// model everywhere means a link is valid wherever it is pasted, and the
// difference between the local build and the public one is chrome copy
// rather than structure. A launcher that wants to skip the front door (the
// desktop app, which has already made the choice for the user) opens
// "/app/" directly instead of being served a different tree.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerAPIRoutes(mux)
	mux.Handle("GET /static/", cacheStatic(http.StripPrefix("/static/", http.FileServerFS(staticFS))))
	mux.HandleFunc("GET /favicon.ico", handleFavicon)
	// Sitemap and llms.txt describe the reading pages, so they belong with the
	// UI rather than in registerAPIRoutes: a deployment that serves only the
	// JSON API would otherwise advertise a sitemap of pages it does not have.
	mux.HandleFunc("GET /sitemap.xml", handleSitemap)
	mux.HandleFunc("GET /llms.txt", handleLLMs)
	mux.HandleFunc("GET /{$}", handleLanding)
	mux.HandleFunc("GET /app/{$}", handleIndex)
	mux.HandleFunc("GET /docs", handleDocs)
	mux.HandleFunc("GET /docs/{$}", handleDocs)
	return mux
}

// APIHandler returns just the JSON endpoints - no /static/, no "/" index -
// for a deployment that wants the API reachable without also publishing
// the reading-view UI (e.g. while the UI is still under active, unreleased
// development).
func (s *Server) APIHandler() http.Handler {
	mux := http.NewServeMux()
	s.registerAPIRoutes(mux)
	return mux
}

// citationsResponse is the JSON envelope for every Citation-bearing
// endpoint - the same shape T26's CLI --json and T20's MCP tools already
// use (citationsPayload/citationsResult), so a client that already knows
// one transport's shape knows this one too. Sources is T31's per-edition
// provenance map (file/license/attribution/T36 homepage_url), added once
// per distinct edition actually present.

// nav carries the neighbouring references for verse-by-verse reading (T50).
// Both fields are omitted when there is no neighbour in that direction -
// the end of the canonical spine, or the edge of what the requested corpus
// carries. Absent means absent: a client tests presence, not a sentinel.
type nav struct {
	Prev *retriever.Ref `json:"prev_ref,omitempty"`
	Next *retriever.Ref `json:"next_ref,omitempty"`
}

type citationsResponse struct {
	Citations []retriever.Citation            `json:"citations"`
	Sources   map[string]retriever.SourceInfo `json:"sources,omitempty"`
	nav
	// Engine is which build produced this result - see mcpserver's
	// citationsResult for why it is carried once per response rather than
	// per Citation, and why a package constant is authoritative for both the
	// binary and the data it read.
	Engine string `json:"engine"`
}

// countResponse is the tally envelope. Deliberately not a citationsResponse:
// it carries no rows and therefore no sources map - there is nothing to
// attribute, only numbers.
type countResponse struct {
	Total  int            `json:"total"`
	ByBook map[string]int `json:"by_book"`
	Engine string         `json:"engine"`
}

// interlinearResponse mirrors citationsResponse for T35's Word shape.
type interlinearResponse struct {
	Words   []interlinear.Word              `json:"words"`
	Sources map[string]retriever.SourceInfo `json:"sources,omitempty"`
	nav
	Engine string `json:"engine"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

// writeError renders err as JSON. A refused over-size query is translated
// here rather than passed through raw: the engine's own text is written for
// a developer or tool caller ("call Count for the tally alone") and carries
// internal call-site prefixes, neither of which helps someone who just typed
// a common word into the search box. The counts also go out as structured
// fields so a client can act on them without parsing the sentence.
func writeError(w http.ResponseWriter, status int, err error) {
	var tooLarge *engine.ResultTooLargeError
	if errors.As(err, &tooLarge) {
		writeJSON(w, status, map[string]any{
			"error": fmt.Sprintf(
				"that query matches %d occurrences, more than this instance returns at once (limit %d) - narrow it to a more specific lemma, or search a smaller range.",
				tooLarge.Matched, tooLarge.Limit),
			"matched": tooLarge.Matched,
			"limit":   tooLarge.Limit,
		})
		return
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func citationsPayload(cs []retriever.Citation) (citationsResponse, error) {
	srcs, err := retriever.SourcesFor(cs)
	if err != nil {
		return citationsResponse{}, err
	}
	return citationsResponse{Citations: cs, Sources: srcs, Engine: version.Version}, nil
}

// lookupPayload is define's response - lexicon.Entry itself already has
// the exact shape wanted (Definition nil-omitted for a Hebrew entry, T34),
// no wrapper needed.
type lookupPayload = lexicon.Entry
