package mcpserver_test

import (
	"os"
	"strings"
	"testing"

	"github.com/jrainsberger/orthotomeo/retriever"
	"github.com/jrainsberger/orthotomeo/sources"
)

// TestPublishedDescriptionsNameEveryEdition guards a failure that is silent
// from inside the code: adding a corpus edition without updating the tool
// descriptions leaves it invisible to every MCP client, because a model only
// knows the editions the schema names. That is exactly what happened when BSB
// was added - four descriptions still listed "KJV, ASV, WEB, Brenton", so no
// caller could discover it existed.
//
// Reading the source text rather than the registered schema is deliberate:
// the strings live in `jsonschema:"..."` struct tags and in Description
// fields, and this asserts on the thing a maintainer actually edits.
func TestPublishedDescriptionsNameEveryEdition(t *testing.T) {
	src, err := os.ReadFile("tools.go")
	if err != nil {
		t.Fatalf("read tools.go: %v", err)
	}
	text := string(src)

	reg, err := sources.Registry()
	if err != nil {
		t.Fatalf("sources.Registry: %v", err)
	}

	for _, s := range reg {
		// Only editions a caller can actually ask for by name, and only ones
		// this build ships - a user-fetched source (T23) is deliberately not
		// advertised.
		if !s.Shippable {
			continue
		}
		if _, known := retriever.IsAlignmentKeyed(s.Code); !known {
			continue
		}
		if !strings.Contains(text, s.Code) {
			t.Errorf("edition %q is queryable but is named nowhere in tools.go - "+
				"an MCP client cannot discover it. Add it to the relevant tool "+
				"and parameter descriptions.", s.Code)
		}
	}
}
