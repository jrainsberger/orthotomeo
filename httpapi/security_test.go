package httpapi

import (
	"testing"

	"github.com/jrainsberger/orthotomeo/sources"
)

// fixtureReg fabricates a registry with one shippable and one non-shippable
// source - the real sources.json has zero non-shippable rows today (there
// is no non-shippable source until T23's user-fetched Rahlfs LXX exists),
// so testing the actual gating logic against a real registry can't yet
// prove the non-shippable branch does anything. Testing shippableEditions/
// requireShippable directly (not through Server, which always calls the
// real sources.Registry()) exercises the exact function T27's acceptance
// criteria describes, against a case the real corpus can't provide yet.
func fixtureReg() []sources.Source {
	return []sources.Source{
		{Code: "KJV", Shippable: true},
		{Code: "Rahlfs-LXX", Shippable: false},
	}
}

func TestShippableEditionsDropsNonShippable(t *testing.T) {
	got := shippableEditions(fixtureReg(), []string{"KJV", "Rahlfs-LXX"})
	if len(got) != 1 || got[0] != "KJV" {
		t.Errorf("got %v, want [KJV] (Rahlfs-LXX dropped, not errored)", got)
	}
}

func TestShippableEditionsEmptyRequestPassesThrough(t *testing.T) {
	got := shippableEditions(fixtureReg(), nil)
	if len(got) != 0 {
		t.Errorf("got %v, want empty (an empty request isn't a security question)", got)
	}
}

// TestShippableEditionsUnknownCodePassesThrough is the inverse of what this
// test used to assert, and the old assertion was the bug.
//
// It claimed an unknown code should be dropped, while its own comment said
// unknown-corpus validation is the engine's job - the comment had the policy
// right and the assertion had it backwards. Dropping unknown codes here means
// the engine's validation never runs, so a typo becomes an empty 200 instead
// of an error: "editions=kjv" returned no citations and no explanation.
//
// This gate exists to withhold known non-shippable sources. Anything else is
// somebody else's error to report.
func TestShippableEditionsUnknownCodePassesThrough(t *testing.T) {
	got := shippableEditions(fixtureReg(), []string{"NOT-A-REAL-SOURCE"})
	if len(got) != 1 || got[0] != "NOT-A-REAL-SOURCE" {
		t.Errorf("got %v, want the unknown code passed through for the engine to reject", got)
	}
}

// TestShippableEditionsIsCaseInsensitive: edition codes resolve without regard
// to case downstream, so a case-sensitive gate would withhold "kjv" as though
// it were a non-shippable source.
func TestShippableEditionsIsCaseInsensitive(t *testing.T) {
	got := shippableEditions(fixtureReg(), []string{"kjv"})
	if len(got) != 1 {
		t.Errorf("got %v, want kjv kept - it is a shippable source, spelled differently", got)
	}
}

func TestRequireShippableErrorsOnKnownNonShippable(t *testing.T) {
	if err := requireShippable(fixtureReg(), "Rahlfs-LXX"); err == nil {
		t.Fatal("expected an error for a known, non-shippable source")
	}
}

func TestRequireShippablePassesKnownShippable(t *testing.T) {
	if err := requireShippable(fixtureReg(), "KJV"); err != nil {
		t.Errorf("unexpected error for a shippable source: %v", err)
	}
}

func TestRequireShippablePassesUnknownCode(t *testing.T) {
	// Deliberately not this gate's job to reject an unknown corpus - that
	// must surface as engine's own validation error, not a shippable-gate
	// error with a worse message.
	if err := requireShippable(fixtureReg(), "NOT-A-REAL-SOURCE"); err != nil {
		t.Errorf("unexpected error for an unknown code: %v", err)
	}
}
