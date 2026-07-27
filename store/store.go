// Package store opens the derived SQLite database and applies the schema.
//
// The corpus files are the source of truth; this database is a regenerable
// build artifact assembled by cmd/build. See docs/erd-v1.svg.
package store

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// SchemaVersion is bumped every time schema.sql adds/renames/drops a column,
// table, or index. It is stamped into the DB via PRAGMA user_version
// (ApplySchema) and checked at read time (engine.Open) so a DB built against
// an older schema.sql fails fast with an actionable "rebuild your DB" error
// instead of a cryptic "no such column" deep inside a query - CREATE TABLE
// IF NOT EXISTS silently keeps an existing table's old shape forever, so
// this is the only signal that a DB predates a schema change.
//
// Indexes count, even though a missing one is never a correctness bug the
// way a missing column is. An unindexed DB still answers every query
// correctly - just by full-scanning 1.35M rows to do it (see
// idx_words_lemma's comment in schema.sql for what that cost in practice).
// A DB that silently kept a v2 shape would be indistinguishable from a
// healthy one except under a profiler, which is exactly the class of
// problem this version stamp exists to make loud.
const SchemaVersion = 3

// StampBuildInfo records which engine version, commit, and time produced
// this DB. Called once by cmd/build after the schema is applied; engine.Open
// reads it back and refuses a mismatch, so this write is what makes
// binary/DB skew detectable at all.
func StampBuildInfo(db *sql.DB, engineVersion, revision string) error {
	_, err := db.Exec(`
		INSERT INTO build_info (id, engine_version, revision, built_at)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			engine_version = excluded.engine_version,
			revision       = excluded.revision,
			built_at       = excluded.built_at`,
		engineVersion, revision, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("stamp build_info: %w", err)
	}
	return nil
}

// BuildInfo is a DB's recorded build provenance, as written by StampBuildInfo.
type BuildInfo struct {
	EngineVersion string `json:"engine_version"`
	Revision      string `json:"revision,omitempty"`
	BuiltAt       string `json:"built_at"`
}

// ReadBuildInfo returns the DB's build provenance. A DB with no row is
// reported as an error rather than a zero value: every DB cmd/build produces
// has one, so its absence means the file was not produced by cmd/build (or
// predates the stamp) and its contents cannot be vouched for.
func ReadBuildInfo(db *sql.DB) (BuildInfo, error) {
	var bi BuildInfo
	err := db.QueryRow(`SELECT engine_version, revision, built_at FROM build_info WHERE id = 1`).
		Scan(&bi.EngineVersion, &bi.Revision, &bi.BuiltAt)
	if errors.Is(err, sql.ErrNoRows) {
		return BuildInfo{}, fmt.Errorf("no build_info row: this DB was not produced by cmd/build")
	}
	if err != nil {
		return BuildInfo{}, fmt.Errorf("read build_info: %w", err)
	}
	return bi, nil
}

// Open opens (creating if needed) the SQLite database at path. The pool is
// pinned to a single connection so per-connection PRAGMAs stay in effect and
// an in-progress build sees a consistent view.
func Open(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;`); err != nil {
		db.Close()
		return nil, fmt.Errorf("set pragmas: %w", err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping %s: %w", path, err)
	}
	return db, nil
}

// Analyze collects index statistics into sqlite_stat1. cmd/build calls it
// once, after every loader has finished, so the numbers describe the
// finished corpus.
//
// This is not an optional tuning pass - idx_words_lemma is actively harmful
// without it, and that is worth spelling out because "add an index, make it
// faster" is the assumption this violates.
//
// With no statistics, SQLite estimates selectivity from the schema alone: it
// sees an equality constraint on idx_words_lemma's leading column
// (source_id) and assumes that narrows the search a lot. It does not -
// there are only about four corpora, so "source_id = ?" selects roughly a
// quarter of every word in the database. The chain walk in
// concord.nextTokenInVerse looks up one word inside one known verse, and
// with no stats the planner preferred idx_words_lemma's fake-narrow
// source_id seek over idx_words_verse's genuinely narrow verse_id seek -
// then repeated that once per anchor. Measured on the real corpus, that
// took ConcordPhrase from 514MB and 1.6s to 5397MB and 65s: a 10x
// REGRESSION caused purely by adding an index.
//
// ANALYZE tells it the truth (source_id has ~4 distinct values, verse_id
// has ~97k) and the choice inverts. Same query, same index, right plan:
// 26MB and 367ms.
//
// The stats live in the DB file, so they ship with it and no reader has to
// remember to do anything. Cost is under a second on the full corpus.
func Analyze(db *sql.DB) error {
	if _, err := db.Exec(`ANALYZE`); err != nil {
		return fmt.Errorf("analyze: %w", err)
	}
	return nil
}

// ApplySchema creates the tables if they do not already exist, and stamps
// the DB with the current SchemaVersion (see its doc comment).
func ApplySchema(db *sql.DB) error {
	if _, err := db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d;`, SchemaVersion)); err != nil {
		return fmt.Errorf("set schema version: %w", err)
	}
	return nil
}
