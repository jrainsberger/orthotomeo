package neighbour_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/jrainsberger/orthotomeo/books"
	"github.com/jrainsberger/orthotomeo/neighbour"
	"github.com/jrainsberger/orthotomeo/retriever"
	"github.com/jrainsberger/orthotomeo/sources"
	"github.com/jrainsberger/orthotomeo/store"
)

// setup builds a deliberately gappy spine: two chapters of Matthew, the end
// of Malachi, and the start of Mark. It is not contiguous scripture, and it
// does not need to be - what is under test is that the walk uses canonical
// book order rather than insertion order, and that it crosses a chapter and
// a book boundary correctly.
//
// Rows are inserted out of canonical order on purpose. Insertion order and
// canonical order agreeing would let a wrong ORDER BY pass, the same trap
// T47 fell into on the concordance.
func setup(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.ApplySchema(db); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if _, err := sources.Seed(db); err != nil {
		t.Fatalf("seed sources: %v", err)
	}
	if _, _, err := books.Seed(db); err != nil {
		t.Fatalf("seed books: %v", err)
	}

	// MRK before MAT, MAL before both - canonical order must win.
	insertVerse(t, db, "MRK", 1, 1)
	insertVerse(t, db, "MAL", 4, 5)
	insertVerse(t, db, "MAL", 4, 6)
	insertVerse(t, db, "MAT", 1, 1)
	insertVerse(t, db, "MAT", 1, 2)
	insertVerse(t, db, "MAT", 2, 1)
	return db
}

func insertVerse(t *testing.T, db *sql.DB, book string, chapter, verse int) int64 {
	t.Helper()
	res, err := db.Exec(`
		INSERT INTO verses (versification, book_id, chapter, verse)
		VALUES ('canonical', (SELECT id FROM books WHERE code = ?), ?, ?)`, book, chapter, verse)
	if err != nil {
		t.Fatalf("insert %s %d:%d: %v", book, chapter, verse, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("last insert id: %v", err)
	}
	return id
}

// source_locator is UNIQUE, so each fixture word needs its own.
var wordSeq int

func insertWord(t *testing.T, db *sql.DB, verseID int64, corpus, surface string) {
	t.Helper()
	wordSeq++
	if _, err := db.Exec(`
		INSERT INTO words (verse_id, source_id, word_no, surface, attestation, editions, source_locator)
		VALUES (?, (SELECT id FROM sources WHERE code = ?), 1, ?, 'N', 'NA28', ?)`,
		verseID, corpus, surface, fmt.Sprintf("loc#%d", wordSeq)); err != nil {
		t.Fatalf("insert word: %v", err)
	}
}

func ref(book string, chapter, verse int) retriever.Ref {
	return retriever.Ref{Book: book, Chapter: chapter, Verse: verse}
}

func TestCanonicalWalk(t *testing.T) {
	db := setup(t)
	tests := []struct {
		name string
		from retriever.Ref
		dir  neighbour.Direction
		want *retriever.Ref // nil = no neighbour in that direction
	}{
		{"next within a chapter", ref("MAT", 1, 1), neighbour.Next, &retriever.Ref{Book: "MAT", Chapter: 1, Verse: 2}},
		{"next across a chapter boundary", ref("MAT", 1, 2), neighbour.Next, &retriever.Ref{Book: "MAT", Chapter: 2, Verse: 1}},
		{"next across a book boundary", ref("MAT", 2, 1), neighbour.Next, &retriever.Ref{Book: "MRK", Chapter: 1, Verse: 1}},
		{"prev within a chapter", ref("MAT", 1, 2), neighbour.Prev, &retriever.Ref{Book: "MAT", Chapter: 1, Verse: 1}},
		{"prev across a chapter boundary", ref("MAT", 2, 1), neighbour.Prev, &retriever.Ref{Book: "MAT", Chapter: 1, Verse: 2}},
		// MAL sorts before MAT canonically despite being inserted second.
		{"prev across a book boundary", ref("MAT", 1, 1), neighbour.Prev, &retriever.Ref{Book: "MAL", Chapter: 4, Verse: 6}},
		{"no next at the last verse", ref("MRK", 1, 1), neighbour.Next, nil},
		{"no prev at the first verse", ref("MAL", 4, 5), neighbour.Prev, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := neighbour.Canonical(db, tt.from, tt.dir)
			if err != nil {
				t.Fatalf("Canonical(%s): %v", tt.from, err)
			}
			switch {
			case tt.want == nil && got != nil:
				t.Errorf("got %s, want no neighbour - a boundary must report absence", got)
			case tt.want != nil && got == nil:
				t.Errorf("got no neighbour, want %s", tt.want)
			case tt.want != nil && *got != *tt.want:
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

// TestInCorpusSkipsVersesTheCorpusDoesNotCarry is the reason this package
// exists rather than the client doing arithmetic. TAGNT holds only the New
// Testament, so the word after Malachi 4:6 is not Matthew 1:1-with-no-words,
// it is nothing at all - and only the engine can know that.
func TestInCorpusSkipsVersesTheCorpusDoesNotCarry(t *testing.T) {
	db := setup(t)
	// TAHOT (Hebrew OT) carries the Malachi verses; TAGNT carries Matthew
	// and Mark. Neither carries the other's.
	mal5 := verseID(t, db, "MAL", 4, 5)
	mal6 := verseID(t, db, "MAL", 4, 6)
	insertWord(t, db, mal5, "TAHOT", "word")
	insertWord(t, db, mal6, "TAHOT", "word")
	insertWord(t, db, verseID(t, db, "MAT", 1, 1), "TAGNT", "Βίβλος")
	insertWord(t, db, verseID(t, db, "MAT", 2, 1), "TAGNT", "Τοῦ")

	t.Run("stops at the corpus edge instead of stepping into an empty verse", func(t *testing.T) {
		got, err := neighbour.InCorpus(db, ref("MAL", 4, 6), neighbour.Next, "TAHOT")
		if err != nil {
			t.Fatalf("InCorpus: %v", err)
		}
		if got != nil {
			t.Errorf("got %s, want no neighbour - TAHOT carries nothing after Malachi", got)
		}
	})

	t.Run("skips a canonical verse the corpus has no words for", func(t *testing.T) {
		// MAT 1:2 is on the spine but has no TAGNT words, so the next
		// TAGNT word-bearing verse after MAT 1:1 is MAT 2:1.
		got, err := neighbour.InCorpus(db, ref("MAT", 1, 1), neighbour.Next, "TAGNT")
		if err != nil {
			t.Fatalf("InCorpus: %v", err)
		}
		if got == nil || *got != (retriever.Ref{Book: "MAT", Chapter: 2, Verse: 1}) {
			t.Errorf("got %v, want MAT.2.1 - MAT.1.2 has no TAGNT words and must be skipped", got)
		}
	})

	t.Run("canonical walk is unaffected by corpus coverage", func(t *testing.T) {
		got, err := neighbour.Canonical(db, ref("MAT", 1, 1), neighbour.Next)
		if err != nil {
			t.Fatalf("Canonical: %v", err)
		}
		if got == nil || *got != (retriever.Ref{Book: "MAT", Chapter: 1, Verse: 2}) {
			t.Errorf("got %v, want MAT.1.2 - the canonical spine does not care which corpus has words", got)
		}
	})
}

// An address the spine does not contain is not a boundary. Reporting nil for
// both directions would quietly describe it as a one-verse corpus, so it is
// an error instead.
func TestUnknownRefIsAnErrorNotAnAbsentNeighbour(t *testing.T) {
	db := setup(t)
	if _, err := neighbour.Canonical(db, ref("MAT", 99, 99), neighbour.Next); err == nil {
		t.Error("expected an error for a reference that is not on the spine")
	}
}

func TestInCorpusRequiresACorpus(t *testing.T) {
	db := setup(t)
	if _, err := neighbour.InCorpus(db, ref("MAT", 1, 1), neighbour.Next, ""); err == nil {
		t.Error("expected an error for an empty corpus")
	}
}

func verseID(t *testing.T, db *sql.DB, book string, chapter, verse int) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRow(`
		SELECT v.id FROM verses v JOIN books b ON b.id = v.book_id
		WHERE v.versification = 'canonical' AND b.code = ? AND v.chapter = ? AND v.verse = ?`,
		book, chapter, verse).Scan(&id); err != nil {
		t.Fatalf("verseID %s %d:%d: %v", book, chapter, verse, err)
	}
	return id
}
