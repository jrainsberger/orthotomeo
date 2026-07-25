package engine_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/jrainsberger/orthotomeo/books"
	"github.com/jrainsberger/orthotomeo/engine"
	"github.com/jrainsberger/orthotomeo/sources"
	"github.com/jrainsberger/orthotomeo/store"
	"github.com/jrainsberger/orthotomeo/version"
)

// buildStampedDB writes a minimal real DB stamped with engineVersion.
func buildStampedDB(t *testing.T, engineVersion string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := store.ApplySchema(db); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if err := store.StampBuildInfo(db, engineVersion, "testrev"); err != nil {
		t.Fatalf("stamp: %v", err)
	}
	if _, err := sources.Seed(db); err != nil {
		t.Fatalf("seed sources: %v", err)
	}
	if _, _, err := books.Seed(db); err != nil {
		t.Fatalf("seed books: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return path
}

// TestOpenRejectsVersionSkew is the point of the whole mechanism. A binary
// reading a DB built by a different engine version produces results that are
// plausible and wrong - every query succeeds, and only the behaviour is
// stale. That actually happened: a 24-day-old binary served a freshly rebuilt
// DB and reported superseded wording for a known-bad Jeremiah alignment, and
// the only way to notice was comparing file timestamps by hand. Open must
// refuse, not warn: a caller that gets an Engine will use whatever it is
// handed, and a wrong citation is worse than no citation.
func TestOpenRejectsVersionSkew(t *testing.T) {
	path := buildStampedDB(t, "0.0.1-not-this-binary")

	e, err := engine.Open(path)
	if err == nil {
		e.Close()
		t.Fatal("Open succeeded on a DB built by a different engine version, want an error")
	}
	// The message has to name both versions, or the reader cannot tell which
	// half to fix - rebuild the DB, or run the matching binary.
	for _, want := range []string{"0.0.1-not-this-binary", version.Version} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// TestOpenAcceptsMatchingVersion is the negative control: the check must not
// reject a DB the current binary actually built.
func TestOpenAcceptsMatchingVersion(t *testing.T) {
	path := buildStampedDB(t, version.Version)

	e, err := engine.Open(path)
	if err != nil {
		t.Fatalf("Open on a matching DB: %v", err)
	}
	defer e.Close()

	if got := e.Version(); got != version.Version {
		t.Errorf("Version() = %q, want %q", got, version.Version)
	}
	bi := e.BuildInfo()
	if bi.EngineVersion != version.Version {
		t.Errorf("BuildInfo().EngineVersion = %q, want %q", bi.EngineVersion, version.Version)
	}
	if bi.Revision != "testrev" {
		t.Errorf("BuildInfo().Revision = %q, want testrev", bi.Revision)
	}
	if bi.BuiltAt == "" {
		t.Error("BuildInfo().BuiltAt is empty - the stamp should record when the DB was built")
	}
}

// TestOpenRejectsUnstampedDB covers a DB with the right schema but no
// build_info row - a file that did not come from cmd/build. Its contents
// cannot be vouched for, so it is refused rather than assumed current.
func TestOpenRejectsUnstampedDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unstamped.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := store.ApplySchema(db); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	e, err := engine.Open(path)
	if err == nil {
		e.Close()
		t.Fatal("Open succeeded on a DB with no build_info row, want an error")
	}
	if !strings.Contains(err.Error(), "cmd/build") {
		t.Errorf("error %q should point the reader at cmd/build", err)
	}
}
