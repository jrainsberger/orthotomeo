package main

import (
	"net/http/httptest"
	"testing"
)

// TestEveryEngineRouteIsMetered is a structural guard, not a behaviour test.
// engineRoutes is a hand-maintained allowlist, and the failure mode of
// forgetting an entry is silent and expensive: the endpoint still works, so
// nothing looks wrong, but it reaches the engine without drawing on any
// budget - an unmetered path to real SQL on a public, unauthenticated
// instance. That happened: /count was added to the API and not added here.
//
// So the list of endpoints is asserted explicitly. A new engine-backed route
// must be added to BOTH engineRoutes and this test, which makes the omission
// impossible to commit rather than merely discouraged.
func TestEveryEngineRouteIsMetered(t *testing.T) {
	// Every REST path that reaches engine.Engine. Keep in sync with
	// httpapi.registerAPIRoutes.
	wantMetered := []string{
		"/verse", "/passage", "/concord", "/parse",
		"/attest", "/interlinear", "/define", "/count",
	}
	for _, path := range wantMetered {
		if !engineRoutes[path] {
			t.Errorf("%s reaches the engine but is not in engineRoutes - it would be served unmetered", path)
		}
		r := httptest.NewRequest("GET", path, nil)
		if got := classify(r); got != classWork {
			t.Errorf("classify(%s) = %v, want classWork", path, got)
		}
	}

	// The converse: routes that do no engine work must stay free, or a page
	// load spends study budget before the visitor has asked anything.
	for _, path := range []string{"/", "/app/", "/docs", "/books", "/robots.txt", "/favicon.ico", "/static/style.css", "/nope"} {
		r := httptest.NewRequest("GET", path, nil)
		if got := classify(r); got != classFree {
			t.Errorf("classify(%s) = %v, want classFree", path, got)
		}
	}

	// engineRoutes must not drift beyond the list above either - an entry
	// here that no longer exists is dead config, and one that was added
	// without updating this test defeats the guard.
	for path := range engineRoutes {
		found := false
		for _, w := range wantMetered {
			if w == path {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("engineRoutes contains %q, which this test does not know about - add it to wantMetered (or remove it)", path)
		}
	}
}
