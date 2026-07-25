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

// Canonical returns the reference immediately before or after ref on the
// canonical spine, or nil if there is none (the very first or very last
// verse). Ordering is canonical book order, then chapter, then verse - the
// same tuple the concordance sorts by.
func Canonical(db *sql.DB, ref retriever.Ref, dir Direction) (*retriever.Ref, error) {
	return step(db, ref, dir, "", nil)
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
	const filter = `
		AND EXISTS (
			SELECT 1 FROM words w
			WHERE w.verse_id = v.id
			  AND w.source_id = (SELECT id FROM sources WHERE code = ?)
		)`
	return step(db, ref, dir, filter, []any{corpus})
}

// step is the shared walk. The comparison is a lexicographic tuple
// (book order, chapter, verse) expressed as a SQL row-value comparison, so
// one indexed scan finds the answer rather than the caller looping.
func step(db *sql.DB, ref retriever.Ref, dir Direction, extraFilter string, extraArgs []any) (*retriever.Ref, error) {
	cmp, order := ">", "ASC"
	if dir == Prev {
		cmp, order = "<", "DESC"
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

	query := fmt.Sprintf(`
		SELECT b.code, v.chapter, v.verse
		FROM verses v JOIN books b ON b.id = v.book_id
		WHERE v.versification = ?
		  AND (b.sort_order, v.chapter, v.verse) %s (?, ?, ?)%s
		ORDER BY b.sort_order %s, v.chapter %s, v.verse %s
		LIMIT 1`, cmp, extraFilter, order, order, order)

	args := append([]any{canonicalVersification, anchorOrder, anchorChapter, anchorVerse}, extraArgs...)

	var out retriever.Ref
	err = db.QueryRow(query, args...).Scan(&out.Book, &out.Chapter, &out.Verse)
	if err == sql.ErrNoRows {
		// No neighbour in this direction. Absence, not failure.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("neighbour %s of %s: %w", order, ref, err)
	}
	return &out, nil
}
