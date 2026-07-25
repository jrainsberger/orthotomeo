// Package version is the single place the engine's version is declared.
//
// It exists because a running binary and the database it reads are built at
// different times, and a mismatch between them is silent in the worst way:
// the DB carries the current data while the binary carries older behaviour,
// so results look plausible and are wrong. That is not hypothetical - a
// 24-day-old binary once served a correctly-rebuilt DB and reported the
// stale wording for a known-bad Jeremiah alignment, and the only way to see
// it was to compare file timestamps by hand.
//
// So Version is compiled into the binary AND stamped into the database by
// cmd/build, and engine.Open refuses to open a DB stamped with a different
// one (see engine.Open). Skew becomes a startup error rather than a subtly
// wrong citation.
//
// Bumping Version therefore requires rebuilding the DB. That is the intended
// trade: the DB is a regenerable build artifact by design (README: "delete it
// and rebuild from the corpus at any time"), and a forced rebuild is much
// cheaper than an undetected mismatch. If UI-only releases ever make the
// churn annoying, the fix is to split a separate DataVersion that only
// changes when loader or query behaviour does - not to weaken the check.
package version

import (
	"runtime/debug"
	"strings"
)

// Version is the engine version, stamped into every DB cmd/build produces
// and checked on every engine.Open. Bump it whenever a change would alter
// what the engine returns for the same corpus.
const Version = "0.2.0"

// Revision reports the VCS commit this binary was built from, or "" when
// that is unavailable (a `go run` of an uncommitted tree, or a build from
// outside a repository). Go records it automatically from Go 1.18 onward -
// no -ldflags needed - so this costs nothing to carry.
//
// A "-dirty" suffix means the working tree had uncommitted changes, which
// is exactly the case where "which code is this?" is least answerable and
// most worth surfacing.
func Revision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	var rev, modified string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			modified = s.Value
		}
	}
	if rev == "" {
		return ""
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if modified == "true" {
		rev += "-dirty"
	}
	return rev
}

// String renders the version for display: "0.2.0" alone, or "0.2.0 (abc123)"
// when a revision is available.
func String() string {
	var b strings.Builder
	b.WriteString(Version)
	if rev := Revision(); rev != "" {
		b.WriteString(" (")
		b.WriteString(rev)
		b.WriteString(")")
	}
	return b.String()
}
