// Package neighbour answers "what reference comes before or after this one"
// against the canonical verse spine (T50).
//
// It exists because adjacency is a fact about the corpus, not arithmetic a
// client should perform. "What follows Matthew 1:25" needs the spine to
// answer: chapter lengths vary, books end, and the last verse of a book is
// followed by the first verse of the next one. Pushing that to callers means
// every transport - browser, CLI, MCP client - reimplements it, and each gets
// the book boundary slightly differently.
//
// Two scopes, because they are genuinely different questions:
//
//   - Canonical: the next verse in the 66-book spine. What /verse wants,
//     since a verse-text edition is asked for by canonical address.
//   - Corpus-scoped: the next verse *the named word corpus actually carries
//     words for*. What /interlinear wants, so Next never lands on an empty
//     result. TAGNT holds only the New Testament and TAHOT only the Old, so
//     the canonical neighbour of Malachi 4:6 exists but has no TAHOT words -
//     stepping there would be a dead end the caller could not have predicted.
//
// Absence is the answer, not an error: Revelation 22:21 has no next, and
// saying so is a fact rather than a failure. Callers get a nil Ref.
package neighbour

import (
	"database/sql"
	"fmt"

	"github.com/jrainsberger/orthotomeo/retriever"
)

// Direction is which way to step.
type Direction int

const (
	Prev Direction = iota
	Next
)

// canonicalVersification is the spine every canonical reference lives on.
// LXX editions carry their own versification tags and are reached through
// alignment, so neighbour walking stays on the canonical spine and never
// tries to step through two numbering systems at once.
const canonicalVersification = "canonical"

// The two walk queries are written out in full rather than assembled from
// fragments, because the parts that differ are the comparison operator and
// the sort direction, and neither can be a bound parameter.
//
// That matters more than it looks. A placeholder binds a *value*, not
// syntax: `ORDER BY ?` is accepted by SQLite and silently sorts by a
// constant - the same value for every row - so the ordering quietly becomes
// arbitrary rather than failing. That is exactly the T47 bug in a new
// costume, and it would pass any test whose fixture happened to be inserted
// in the right order. An operator cannot be bound at all.
//
// So the choice is string-building or two literals, and two literals win:
// nothing user-supplied can reach the statement text by construction, which
// beats a reader having to trace each interpolated variable back to an enum
// to satisfy themselves it is safe.
//
// The corpus filter stays in both, guarded by an empty-string check so one
// statement serves the canonical and corpus-scoped walks. Binding it rather
// than concatenating it is what keeps the count at two.
const (
	nextQuery = `
		SELECT b.code, v.chapter, v.verse
		FROM verses v
		JOIN books b ON b.id = v.book_id
		WHERE v.versification = ?
		  AND (b.sort_order, v.chapter, v.verse) > (?, ?, ?)
		  AND (? = '' OR EXISTS (
		        SELECT 1 FROM words w
		        WHERE w.verse_id = v.id
		          AND w.source_id = (SELECT id FROM sources WHERE code = ?)))
		ORDER BY b.sort_order ASC, v.chapter ASC, v.verse ASC
		LIMIT 1`

	prevQuery = `
		SELECT b.code, v.chapter, v.verse
		FROM verses v
		JOIN books b ON b.id = v.book_id
		WHERE v.versification = ?
		  AND (b.sort_order, v.chapter, v.verse) < (?, ?, ?)
		  AND (? = '' OR EXISTS (
		        SELECT 1 FROM words w
		        WHERE w.verse_id = v.id
		          AND w.source_id = (SELECT id FROM sources WHERE code = ?)))
		ORDER BY b.sort_order DESC, v.chapter DESC, v.verse DESC
		LIMIT 1`
)

// Canonical returns the reference immediately before or after ref on the
// canonical spine, or nil if there is none (the very first or very last
// verse). Ordering is canonical book order, then chapter, then verse - the
// same tuple the concordance sorts by.
func Canonical(db *sql.DB, ref retriever.Ref, dir Direction) (*retriever.Ref, error) {
	return step(db, ref, dir, "")
}

// InCorpus returns the nearest reference in the given direction that the
// named word corpus actually carries words for. It skips over canonical
// verses the corpus has nothing at, so the caller never gets handed a
// reference that would render empty.
//
// The skip is what makes the boundary honest: asking for the word after
// Malachi 4:6 in TAHOT returns nothing at all rather than Matthew 1:1 with
// no words in it.
func InCorpus(db *sql.DB, ref retriever.Ref, dir Direction, corpus string) (*retriever.Ref, error) {
	if corpus == "" {
		return nil, fmt.Errorf("neighbour.InCorpus: empty corpus")
	}
	return step(db, ref, dir, corpus)
}

// step is the shared walk. The comparison is a lexicographic tuple
// (book order, chapter, verse) expressed as a SQL row-value comparison, so
// one scan finds the answer rather than the caller looping.
//
// corpus == "" means the canonical spine; the queries above disable their
// own words filter on an empty string, so the same statement serves both.
func step(db *sql.DB, ref retriever.Ref, dir Direction, corpus string) (*retriever.Ref, error) {
	query := nextQuery
	if dir == Prev {
		query = prevQuery
	}

	// The anchor's own position. A reference the spine does not contain has
	// no neighbours - an unknown address is not a boundary, and reporting
	// nil for both directions would quietly imply a one-verse corpus.
	var anchorOrder, anchorChapter, anchorVerse int
	err := db.QueryRow(`
		SELECT b.sort_order, v.chapter, v.verse
		FROM verses v JOIN books b ON b.id = v.book_id
		WHERE v.versification = ? AND b.code = ? AND v.chapter = ? AND v.verse = ?`,
		canonicalVersification, ref.Book, ref.Chapter, ref.Verse,
	).Scan(&anchorOrder, &anchorChapter, &anchorVerse)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("neighbour: %s is not on the canonical spine", ref)
	}
	if err != nil {
		return nil, fmt.Errorf("neighbour anchor %s: %w", ref, err)
	}

	var out retriever.Ref
	err = db.QueryRow(query,
		canonicalVersification, anchorOrder, anchorChapter, anchorVerse, corpus, corpus,
	).Scan(&out.Book, &out.Chapter, &out.Verse)
	if err == sql.ErrNoRows {
		// No neighbour in this direction. Absence, not failure.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("neighbour of %s (dir %d): %w", ref, dir, err)
	}
	return &out, nil
}
