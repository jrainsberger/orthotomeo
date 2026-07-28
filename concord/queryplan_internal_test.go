package concord

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jrainsberger/orthotomeo/books"
	"github.com/jrainsberger/orthotomeo/sources"
	"github.com/jrainsberger/orthotomeo/store"
)

// Query-plan regression tests (v0.3.1).
//
// These pin the ONE property that separates a concordance request costing
// tens of megabytes of I/O from one costing hundreds: that the lemma
// queries reach words through idx_words_lemma instead of scanning the
// table. Nothing else in the suite can catch a regression here - every
// correctness test still passes when the planner falls back to a full
// scan, because a full scan returns exactly the right answer, just by
// reading 1.35M rows to do it. The symptom is invisible without a
// profiler, which is why it survived to v0.3.0 unnoticed.
//
// A regression would most likely arrive as an innocent-looking edit:
// dropping the index from schema.sql, reordering its columns, or rewording
// a WHERE clause so it no longer matches the index prefix. Any of those
// turn these red.
//
// The fixture is schema-only and carries no rows. SQLite chooses a plan
// from the schema and its indexes, not from the data (no ANALYZE is run
// here or by cmd/build), so an empty table exercises the real decision
// while keeping the test instant and independent of the built corpus -
// data/orthotomeo.db is a gitignored build artifact and must never be a
// test dependency.
func planFor(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("explain %q: %v", query, err)
	}
	defer rows.Close()

	var steps []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan row: %v", err)
		}
		steps = append(steps, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return strings.Join(steps, "\n")
}

// planFixture builds a DB whose SHAPE mirrors the real corpus in the two
// respects the planner actually reasons about, then runs store.Analyze so
// the plans below are chosen the same way cmd/build's output would choose
// them:
//
//   - a verse holds FEWER words than a lemma has occurrences, so seeking by
//     verse_id is the more selective way into the words table;
//   - source_id barely narrows anything (a handful of corpora).
//
// Those ratios, not the absolute row counts, are what the planner compares,
// and getting them right is the whole point of this fixture. On the real
// corpus ANALYZE records 19 rows per verse_id against 59 per
// (source_id, lemma) - so verse wins. An earlier version of this fixture
// used 10 words per verse and 600 distinct lemmas, which inverts that (10
// vs 7) and made SQLite correctly prefer idx_words_lemma, failing a test
// that was right about production. The numbers below track the real
// corpus's shape deliberately; if the corpus's shape ever changes
// materially, these should follow it.
//
// An empty fixture is worse still: with no statistics at all SQLite guesses
// from the schema alone, and guesses wrong in exactly the direction that
// caused the ConcordPhrase regression.
func planFixture(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "plan.db"))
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

	var bookID int64
	if err := db.QueryRow(`SELECT id FROM books WHERE code = 'MAT'`).Scan(&bookID); err != nil {
		t.Fatalf("book lookup: %v", err)
	}
	var sourceID int64
	if err := db.QueryRow(`SELECT id FROM sources WHERE code = 'TAGNT'`).Scan(&sourceID); err != nil {
		t.Fatalf("source lookup: %v", err)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	insVerse, err := tx.Prepare(`INSERT INTO verses (versification, book_id, chapter, verse) VALUES ('canonical', ?, ?, ?)`)
	if err != nil {
		t.Fatalf("prepare verse: %v", err)
	}
	insWord, err := tx.Prepare(`
		INSERT INTO words (verse_id, source_id, word_no, surface, lemma, dstrong, morph_code, attestation, editions, source_locator)
		VALUES (?, ?, ?, ?, ?, ?, 'N-NSF', 'NKO', 'NA28', ?)`)
	if err != nil {
		t.Fatalf("prepare word: %v", err)
	}
	// Mirrors the real corpus's selectivity: ~19 words per verse, and
	// enough repetition that a lemma averages ~59 occurrences.
	const (
		verses        = 400
		wordsPerVerse = 19
		distinctLemma = (verses * wordsPerVerse) / 59
	)
	for v := 1; v <= verses; v++ {
		res, err := insVerse.Exec(bookID, 1+v/40, v)
		if err != nil {
			t.Fatalf("insert verse %d: %v", v, err)
		}
		verseID, err := res.LastInsertId()
		if err != nil {
			t.Fatalf("verse id: %v", err)
		}
		for w := 1; w <= wordsPerVerse; w++ {
			lemma := fmt.Sprintf("λ%d", (v*wordsPerVerse+w)%distinctLemma)
			locator := fmt.Sprintf("Mat.%d.%d.%d", 1+v/40, v, w)
			if _, err := insWord.Exec(verseID, sourceID, w, lemma, lemma, "G0001", locator); err != nil {
				t.Fatalf("insert word: %v", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := store.Analyze(db); err != nil {
		t.Fatalf("analyze: %v", err)
	}
	return db
}

// TestLemmaVariantsPlanUsesCoveringIndex is the sharpest of these: the
// DISTINCT scan is the statement that ran four times per request before
// v0.3.1, and (source_id, lemma) is chosen specifically so it can serve
// this one as a covering index - the values arrive grouped and sorted, so
// SQLite needs neither the table nor a temp B-tree.
func TestLemmaVariantsPlanUsesCoveringIndex(t *testing.T) {
	db := planFixture(t)
	plan := planFor(t, db, lemmaVariantsSQL, 1)

	if !strings.Contains(plan, "idx_words_lemma") {
		t.Errorf("resolveLemmaVariants no longer uses idx_words_lemma - it is scanning the words table.\nplan:\n%s", plan)
	}
	if strings.Contains(plan, "TEMP B-TREE") {
		t.Errorf("resolveLemmaVariants is building a temp B-TREE for DISTINCT - the index is no longer covering, "+
			"which usually means its column order changed.\nplan:\n%s", plan)
	}
	if strings.Contains(plan, "SCAN words\n") || strings.HasSuffix(plan, "SCAN words") {
		t.Errorf("resolveLemmaVariants is doing a full table scan of words.\nplan:\n%s", plan)
	}
}

// TestLemmaMatchPlansUseIndex covers the two statements built from
// matchClause. They cannot seek - matchClause's compound-lemma patterns
// include leading-wildcard LIKEs by design (see its doc comment) - so the
// win here is narrower and worth stating precisely: the scan must happen
// against the covering index, never against the table. That is the
// difference between reading ~24MB and reading ~213MB.
func TestLemmaMatchPlansUseIndex(t *testing.T) {
	db := planFixture(t)
	clause, args := matchClause("w.lemma", []string{"λόγος"})

	tests := []struct {
		name  string
		query string
		args  []any
	}{
		{
			name:  "countMatches",
			query: fmt.Sprintf(`SELECT COUNT(*) FROM words w WHERE (%s) AND w.source_id = ?`, clause),
			args:  append(append([]any{}, args...), 1),
		},
		{
			name: "wordsMatching",
			query: fmt.Sprintf(`
				SELECT w.id, w.verse_id, v.book_id, v.chapter, v.verse, w.word_no,
				       COALESCE(w.surface,''), COALESCE(w.lemma,''), COALESCE(w.dstrong,''),
				       COALESCE(w.morph_code,''), w.attestation, w.editions, w.source_locator,
				       COALESCE(w.translit,'')
				FROM words w
				JOIN verses v ON v.id = w.verse_id
				JOIN books b ON b.id = v.book_id
				WHERE (%s) AND w.source_id = ?
				ORDER BY b.sort_order, v.chapter, v.verse, w.word_no`, clause),
			args: append(append([]any{}, args...), 1),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := planFor(t, db, tc.query, tc.args...)
			if !strings.Contains(plan, "idx_words_lemma") {
				t.Errorf("%s reaches words without idx_words_lemma - this is the full-table-scan regression "+
					"v0.3.1 fixed (672MB of reads per request).\nplan:\n%s", tc.name, plan)
			}
		})
	}
}

// TestWordsStatisticsArePresent guards the OTHER half of the lemma index:
// the statistics that make it safe.
//
// idx_words_lemma is a performance regression on its own. The chain walk in
// concord.nextTokenInVerse looks up one word inside one known verse and
// runs once per anchor; with the index present but no statistics, that
// lookup cost 2.99MB of reads instead of 0.01MB - 300x - and took
// ConcordPhrase from 514MB/1.6s to 5397MB/65s. ANALYZE is what inverts the
// planner's choice back.
//
// This asserts the mechanism (statistics exist for the words table), not
// the plan, and that is a deliberate choice rather than a weaker
// substitute. EXPLAIN QUERY PLAN cannot see this difference: on the real
// corpus it prints the identical line - "SEARCH w USING INDEX
// idx_words_lemma (source_id=?)" - for both the 0.01MB and the 2.99MB
// execution of that statement. A plan-text assertion here would have been
// worse than none: it fails against a correctly built production DB while
// still not measuring the thing that actually differs. Verified by
// measurement before being written this way, not assumed.
//
// The lemma-query plans above ARE checkable by plan text - they were
// confirmed against the real analyzed corpus (COVERING INDEX, no temp
// B-tree) - which is why those keep their assertions and this one does not.
func TestWordsStatisticsArePresent(t *testing.T) {
	db := planFixture(t)

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_stat1'`).Scan(&n); err != nil {
		t.Fatalf("look for sqlite_stat1: %v", err)
	}
	if n == 0 {
		t.Fatal("sqlite_stat1 is missing - store.Analyze did not run. " +
			"idx_words_lemma makes ConcordPhrase ~10x slower without statistics (see store.Analyze).")
	}

	for _, idx := range []string{"idx_words_lemma", "idx_words_verse"} {
		var stat string
		err := db.QueryRow(`SELECT stat FROM sqlite_stat1 WHERE tbl = 'words' AND idx = ?`, idx).Scan(&stat)
		if err == sql.ErrNoRows {
			t.Errorf("no statistics recorded for %s - the planner cannot compare it against the alternatives", idx)
			continue
		}
		if err != nil {
			t.Fatalf("read stat for %s: %v", idx, err)
		}
		if strings.TrimSpace(stat) == "" {
			t.Errorf("empty statistics for %s", idx)
		}
	}
}

// TestSchemaDeclaresLemmaIndex fails loudly if the index is dropped from
// schema.sql outright, with a clearer message than the plan assertions
// above would give. It also pins the column ORDER, which the plan tests
// only detect indirectly (via the temp B-TREE check) - (lemma, source_id)
// would still be used by some of these queries while losing the covering
// property that makes the DISTINCT free.
func TestSchemaDeclaresLemmaIndex(t *testing.T) {
	db := planFixture(t)

	var ddl string
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'idx_words_lemma'`).Scan(&ddl)
	if err == sql.ErrNoRows {
		t.Fatal("idx_words_lemma is missing from schema.sql - every lemma concordance query is now a full scan of words")
	}
	if err != nil {
		t.Fatalf("look up idx_words_lemma: %v", err)
	}

	normalized := strings.Join(strings.Fields(ddl), " ")
	const want = "ON words(source_id, lemma)"
	if !strings.Contains(normalized, want) {
		t.Errorf("idx_words_lemma column order changed\n got: %s\nwant it to contain: %s\n"+
			"(source_id first is what confines the walk to one corpus; lemma second is what makes the index "+
			"covering for the DISTINCT in resolveLemmaVariants)", normalized, want)
	}
}
