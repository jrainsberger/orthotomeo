// Package retriever is the read-only reference-resolution and citation
// surface for the built DB (Concord spec §3-5). It never decides what a
// text means - it guarantees a Ref maps to a Citation with real,
// re-fetchable provenance, and that cross-edition divergence is surfaced as
// data (a Caveat), never a silent shift (invariant #4). Ticket 15.
package retriever

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jrainsberger/orthotomeo/recension"
	"github.com/jrainsberger/orthotomeo/sources"
	"github.com/jrainsberger/orthotomeo/verses"
)

// Ref is a canonical, edition-neutral reference: a USFM book code
// (books.code, e.g. "GEN", "PSA") plus chapter and verse on the canonical
// (KJV-based) spine. Every retriever call takes a canonical Ref and maps it
// OUT to each edition's own address - never the reverse (invariant #4:
// reconcile at read time, never assume 1:1 across editions).
type Ref struct {
	Book    string `json:"book"`
	Chapter int    `json:"chapter"`
	Verse   int    `json:"verse"`
}

func (r Ref) dotted() string {
	return fmt.Sprintf("%s.%d.%d", r.Book, r.Chapter, r.Verse)
}

// String renders the dotted form (e.g. "PSA.9.1") used in caveats and logs.
func (r Ref) String() string { return r.dotted() }

// RefRange is a contiguous span within a single book, inclusive of both
// ends. GetPassage rejects a range spanning two books - "the same book"
// isn't well-defined across editions with different canons/versification
// (invariant #4), so a caller wanting a cross-book span must issue separate
// calls.
type RefRange struct {
	Start, End Ref
}

// Address is where a Ref lives in one edition, or a documented absence.
// Exists:false is itself data (T4b: canonical-only or edition-only content
// is not a bug), never an error.
type Address struct {
	Edition string `json:"edition"`
	File    string `json:"file"`
	Locator string `json:"locator"`
	Exists  bool   `json:"exists"`
}

// Resolution is the full cross-edition picture for one Ref.
type Resolution struct {
	Ref       Ref       `json:"ref"`
	Addresses []Address `json:"addresses"`
	Caveats   []string  `json:"caveats"`
}

// Confidence marks whether a Citation's provenance is a direct row (High)
// or reached through T4b's deterministic-but-imperfect verse alignment
// (Flagged - see Caveat for why).
type Confidence string

const (
	ConfidenceHigh    Confidence = "High"
	ConfidenceFlagged Confidence = "Flagged"
)

// Citation is one verbatim, provenance-bearing result row - the unit every
// retriever call returns (Concord spec §5). Lemma/DStrong/Grammar/
// Attestation/Manuscripts are populated only by the tickets that carry them
// (T17/T18); T15 leaves them zero-valued.
//
// Citation deliberately does NOT carry its own source file (T31): every
// Citation in a single-corpus call shares one Edition, and Edition is
// already, unconditionally, the exact sources.json join key (every
// construction site sets it to info.sourceCode/corpus verbatim) - repeating
// the full file path per row was measured, real waste (an 18-word verse
// repeated the identical string 18 times). SourcesFor builds the
// once-per-distinct-edition lookup a caller wraps around a []Citation
// instead.
type Citation struct {
	Ref         Ref        `json:"ref"`
	Edition     string     `json:"edition"`
	Text        string     `json:"text"`
	Locator     string     `json:"locator"`
	Lemma       string     `json:"lemma,omitempty"`
	Translit    string     `json:"translit,omitempty"`
	DStrong     string     `json:"dstrong,omitempty"`
	Grammar     string     `json:"grammar,omitempty"`
	Attestation string     `json:"attestation,omitempty"`
	Manuscripts string     `json:"manuscripts,omitempty"`
	Confidence  Confidence `json:"confidence"`
	Caveat      string     `json:"caveat,omitempty"`
}

// SourceInfo is one edition's provenance metadata for the top-level
// "sources" map every transport wraps around its Citations (T31) - added
// once per distinct edition actually present in a result, never repeated
// per Citation the way a per-row source file used to be. HomepageURL (T36) is
// a human-facing reference link (the project's site/repo), distinct from
// sources.Source's FetchURL (a download endpoint, only set for non-shippable
// user-fetched sources) - it deliberately lives only here, not on cite.Cite's
// per-line Markdown output, for the same reason SourceFile was moved out in
// T31: it's identical across every row of a single-corpus result.
type SourceInfo struct {
	// Name is the edition's own title ("King James Version (1769)"). The
	// code alone is jargon and the path is an implementation detail of this
	// build; a reader deciding whether to trust a citation wants the name of
	// the edition it came from. File stays - it is the receipt, and the
	// provenance drawer still shows it.
	Name        string `json:"name"`
	File        string `json:"file"`
	License     string `json:"license"`
	Attribution string `json:"attribution,omitempty"`
	HomepageURL string `json:"homepage_url,omitempty"`
}

// SourcesFor collects the sources.json entry for every distinct edition
// appearing in citations, keyed by edition code. A Citation with no Edition
// (a placeholder row with nothing to cite at all) is skipped, not an error;
// a real Edition code with no sources.json entry IS an error - it means the
// corpus and the provenance registry have drifted out of sync, which
// should never happen and must not be swallowed (invariant #3's spirit -
// raise on a real inconsistency, don't guess).
func SourcesFor(citations []Citation) (map[string]SourceInfo, error) {
	reg, err := sources.Registry()
	if err != nil {
		return nil, fmt.Errorf("SourcesFor: %w", err)
	}
	byCode := make(map[string]sources.Source, len(reg))
	for _, s := range reg {
		byCode[s.Code] = s
	}

	out := make(map[string]SourceInfo)
	for _, c := range citations {
		if c.Edition == "" {
			continue
		}
		if _, ok := out[c.Edition]; ok {
			continue
		}
		s, ok := byCode[c.Edition]
		if !ok {
			return nil, fmt.Errorf("SourcesFor: edition %q has no sources.json entry", c.Edition)
		}
		out[c.Edition] = SourceInfo{Name: s.FullName, File: s.SourceFile, License: s.License, Attribution: s.Attribution, HomepageURL: s.HomepageURL}
	}
	return out, nil
}

// editionInfo describes how one sources.code reaches a canonical Ref.
// canonicalKeyed editions (alignment=false) were loaded by resolving
// directly against the canonical verses spine (T7/T8/T10/T11), so their
// verse_id IS the canonical verse's id. alignment=true editions own their
// own versification (T9/T12/T13) and are related to canonical only through
// T4b's verse_alignment table - never a verse-number guess.
type editionInfo struct {
	sourceCode string
	table      string // "verse_text" | "words"
	alignment  bool
}

// verseTextEditions is the subset GetVerse/GetPassage serve: sources that
// carry continuous verbatim prose (verse_text). TAGNT/TAHOT/Swete/OSS are
// word-tagged streams, not prose, and are out of GetVerse's scope by design
// (T17 Parse/Lemmatize is their surface).
var verseTextEditions = map[string]editionInfo{
	"KJV":     {"KJV", "verse_text", false},
	"ASV":     {"ASV", "verse_text", false},
	"WEB":     {"WEB", "verse_text", false},
	"BSB":     {"BSB", "verse_text", false},
	"Brenton": {"Brenton", "verse_text", true},
}

// allEditions is every per-verse content edition ResolveRef reports on, in
// a fixed, deterministic order (never range over the map - invariant #9).
// resolveVerseTextEdition looks an edition code up without caring about case.
// Book names already resolve this way ("john", "John", "JHN"), and an API
// where one identifier is case-insensitive and the next is not is an API that
// will be got wrong - it was, with editions=kjv.
//
// Matching is on the code only; the canonical spelling from the table is what
// comes back, so everything downstream still sees "KJV" and "Brenton".
func resolveVerseTextEdition(code string) (editionInfo, bool) {
	if info, ok := verseTextEditions[code]; ok {
		return info, true
	}
	for k, info := range verseTextEditions {
		if strings.EqualFold(k, code) {
			return info, true
		}
	}
	return editionInfo{}, false
}

// verseTextEditionNames lists the valid codes for an error message, sorted so
// the message is deterministic. Derived from the table rather than written out
// beside it: the hardcoded list in this error had already gone stale, still
// naming four editions after BSB was added.
func verseTextEditionNames() string {
	names := make([]string, 0, len(verseTextEditions))
	for k := range verseTextEditions {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

var allEditions = map[string]editionInfo{
	"KJV":           {"KJV", "verse_text", false},
	"ASV":           {"ASV", "verse_text", false},
	"WEB":           {"WEB", "verse_text", false},
	"BSB":           {"BSB", "verse_text", false},
	"Brenton":       {"Brenton", "verse_text", true},
	"TAGNT":         {"TAGNT", "words", false},
	"TAHOT":         {"TAHOT", "words", false},
	"Swete":         {"Swete", "words", true},
	"OSS-LXX-lemma": {"OSS-LXX-lemma", "words", true},
}

var editionOrder = []string{"KJV", "ASV", "WEB", "BSB", "Brenton", "TAGNT", "TAHOT", "Swete", "OSS-LXX-lemma"}

// IsAlignmentKeyed reports whether sourceCode's verse rows are reached only
// through T4b's verse_alignment (true - Brenton/Swete/OSS) or share the
// canonical verses spine directly (false - KJV/ASV/WEB/TAGNT/TAHOT). known
// is false for a sourceCode this package doesn't recognize as a per-verse
// content edition. Exported so other Phase 5 tickets (T16 concordance) that
// also need to map a words/verse_text row back to a canonical Ref don't
// have to re-derive this table.
func IsAlignmentKeyed(sourceCode string) (alignmentKeyed, known bool) {
	info, ok := allEditions[sourceCode]
	if !ok {
		return false, false
	}
	return info.alignment, true
}

// IsWordCorpus reports whether sourceCode carries word-tagged rows (the
// `words` table) rather than continuous prose (`verse_text`) - the four
// corpora T16 (concord), T17 (parse), and T18 (attestation) operate over:
// TAGNT, TAHOT, Swete, OSS-LXX-lemma. Exported as the single source of
// truth so those packages don't each maintain their own copy of this table.
func IsWordCorpus(sourceCode string) bool {
	info, ok := allEditions[sourceCode]
	return ok && info.table == "words"
}

// AlignedVerse is one edition verse a canonical Ref maps to via T4b's
// verse_alignment (forward direction: canonical -> edition).
type AlignedVerse struct {
	VerseID        int64
	Chapter, Verse int
	Relation       string
	Confidence     float64
}

// ResolveEditionVerses maps a canonical ref to every verse it corresponds
// to in corpus: exactly one for a canonical-keyed corpus (Relation "exact",
// Confidence 1.0 - there's no alignment step, the canonical verses row IS
// corpus's row), zero or more for an alignment-keyed corpus via T4b's
// verse_alignment - zero means no counterpart (edition-only content or an
// unaligned gap), more than one means ref was T4b-divided into several
// edition verses. This is the third ticket (T15, T17, T18) needing this
// exact "reach an edition's own verse(s) from a canonical Ref" mapping, so
// it's a shared, exported primitive rather than a fourth private copy.
func ResolveEditionVerses(db *sql.DB, ref Ref, corpus string) ([]AlignedVerse, error) {
	canonRes, err := verses.NewResolver(db, "usfm", verses.Canonical)
	if err != nil {
		return nil, err
	}
	canonicalID, err := canonRes.Resolve(ref.dotted())
	if err != nil {
		return nil, fmt.Errorf("ResolveEditionVerses %s: %w", ref, err)
	}

	alignmentKeyed, known := IsAlignmentKeyed(corpus)
	if !known {
		return nil, fmt.Errorf("ResolveEditionVerses: unknown corpus %q", corpus)
	}
	if !alignmentKeyed {
		return []AlignedVerse{{VerseID: canonicalID, Chapter: ref.Chapter, Verse: ref.Verse, Relation: "exact", Confidence: 1.0}}, nil
	}

	rows, err := db.Query(`
		SELECT va.edition_verse_id, v.chapter, v.verse, va.relation, va.confidence
		FROM verse_alignment va
		JOIN verses v ON v.id = va.edition_verse_id
		WHERE va.canonical_verse_id = ? AND va.source_id = (SELECT id FROM sources WHERE code = ?)
		ORDER BY va.id`, canonicalID, corpus)
	if err != nil {
		return nil, fmt.Errorf("ResolveEditionVerses %s: %w", corpus, err)
	}
	defer rows.Close()

	var out []AlignedVerse
	for rows.Next() {
		var a AlignedVerse
		if err := rows.Scan(&a.VerseID, &a.Chapter, &a.Verse, &a.Relation, &a.Confidence); err != nil {
			return nil, fmt.Errorf("ResolveEditionVerses scan: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ResolveRef reports, for every per-verse content edition, whether ref has
// a counterpart there and where - never silently omitting an edition that
// lacks one (Concord spec §3: "the analysis is never handed a silently-
// shifted verse").
func ResolveRef(db *sql.DB, ref Ref) (Resolution, error) {
	res := Resolution{Ref: ref}

	canonRes, err := verses.NewResolver(db, "usfm", verses.Canonical)
	if err != nil {
		return res, err
	}
	canonicalID, err := canonRes.Resolve(ref.dotted())
	if err != nil {
		res.Caveats = append(res.Caveats, fmt.Sprintf("%s does not exist on the canonical spine", ref))
		return res, nil
	}

	for _, code := range editionOrder {
		info := allEditions[code]
		if !info.alignment {
			addr, err := canonicalAddress(db, canonicalID, info)
			if err != nil {
				return res, err
			}
			res.Addresses = append(res.Addresses, addr)
			if !addr.Exists {
				res.Caveats = append(res.Caveats, fmt.Sprintf("%s: no row for %s", code, ref))
			}
			continue
		}
		addrs, caveats, err := alignedAddresses(db, canonicalID, ref, info)
		if err != nil {
			return res, err
		}
		res.Addresses = append(res.Addresses, addrs...)
		res.Caveats = append(res.Caveats, caveats...)
	}
	return res, nil
}

func canonicalAddress(db *sql.DB, canonicalID int64, info editionInfo) (Address, error) {
	file, err := sourceFile(db, info.sourceCode)
	if err != nil {
		return Address{}, err
	}

	switch info.table {
	case "verse_text":
		var locator string
		err := db.QueryRow(`
			SELECT native_ref FROM verse_text
			WHERE verse_id = ? AND source_id = (SELECT id FROM sources WHERE code = ?)`,
			canonicalID, info.sourceCode).Scan(&locator)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return Address{Edition: info.sourceCode, File: file, Exists: false}, nil
		case err != nil:
			return Address{}, fmt.Errorf("canonicalAddress %s: %w", info.sourceCode, err)
		}
		return Address{Edition: info.sourceCode, File: file, Locator: locator, Exists: true}, nil
	case "words":
		var n int
		if err := db.QueryRow(`
			SELECT COUNT(*) FROM words
			WHERE verse_id = ? AND source_id = (SELECT id FROM sources WHERE code = ?)`,
			canonicalID, info.sourceCode).Scan(&n); err != nil {
			return Address{}, fmt.Errorf("canonicalAddress %s: %w", info.sourceCode, err)
		}
		return Address{Edition: info.sourceCode, File: file, Exists: n > 0}, nil
	default:
		return Address{}, fmt.Errorf("canonicalAddress: unknown table %q", info.table)
	}
}

func alignedAddresses(db *sql.DB, canonicalID int64, ref Ref, info editionInfo) ([]Address, []string, error) {
	file, err := sourceFile(db, info.sourceCode)
	if err != nil {
		return nil, nil, err
	}

	rows, err := db.Query(`
		SELECT v.chapter, v.verse, va.relation, va.confidence
		FROM verse_alignment va
		JOIN verses v ON v.id = va.edition_verse_id
		WHERE va.canonical_verse_id = ? AND va.source_id = (SELECT id FROM sources WHERE code = ?)
		ORDER BY va.id`, canonicalID, info.sourceCode)
	if err != nil {
		return nil, nil, fmt.Errorf("alignedAddresses %s: %w", info.sourceCode, err)
	}
	defer rows.Close()

	var addrs []Address
	var caveats []string
	for rows.Next() {
		var ch, v int
		var relation string
		var confidence float64
		if err := rows.Scan(&ch, &v, &relation, &confidence); err != nil {
			return nil, nil, fmt.Errorf("alignedAddresses %s scan: %w", info.sourceCode, err)
		}
		locator := (Ref{Book: ref.Book, Chapter: ch, Verse: v}).dotted()
		addrs = append(addrs, Address{Edition: info.sourceCode, File: file, Locator: locator, Exists: true})
		if relation != "exact" {
			caveats = append(caveats, fmt.Sprintf("%s: %s of %s (confidence %.2f)", info.sourceCode, relation, locator, confidence))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(addrs) == 0 {
		addrs = append(addrs, Address{Edition: info.sourceCode, File: file, Exists: false})
		caveats = append(caveats, noAlignmentCaveat(info.sourceCode, ref))
	}
	return addrs, caveats, nil
}

// noAlignmentCaveat explains why a canonical verse has no aligned counterpart
// in an edition. For a recension-divergent book (Jeremiah vs the LXX) it says
// so specifically - the reordered material has no asserted verse-level
// correspondence - rather than the generic "canonical-only or gap" wording,
// which would let a consumer wrongly conclude the material is simply absent
// from the edition when it is present under a different structure (T2; see
// docs/known-issue-jeremiah-alignment.md).
func noAlignmentCaveat(sourceCode string, ref Ref) string {
	if recension.IsDivergent(ref.Book, sourceCode) {
		return fmt.Sprintf("%s: no verse-level correspondence asserted for %s - the %s witness of this book is a different recension (the material is reordered), not a renumbering; consult it in its own numbering", sourceCode, ref, sourceCode)
	}
	return fmt.Sprintf("%s: no aligned verse for %s (canonical-only content or an unaligned gap - T4b)", sourceCode, ref)
}

// GetVerse returns one Citation per requested edition (more than one for an
// edition where T4b recorded a merge/divide). An edition that legitimately
// has no counterpart still produces a Citation - empty Text, Flagged, with
// a Caveat - so its absence is data in the result set, not a gap the caller
// has to separately detect.
func GetVerse(db *sql.DB, ref Ref, editions []string) ([]Citation, error) {
	canonRes, err := verses.NewResolver(db, "usfm", verses.Canonical)
	if err != nil {
		return nil, err
	}
	canonicalID, err := canonRes.Resolve(ref.dotted())
	if err != nil {
		return nil, fmt.Errorf("GetVerse %s: %w", ref, err)
	}

	// No editions is a question with no answer, not an answer of none. The
	// loop below simply would not run, so the caller got an empty result that
	// looks exactly like "this verse has no text" - the same silence a wrong
	// edition code produced. Say what is missing instead. Checked here rather
	// than in the HTTP layer so the MCP surface gets it too.
	if len(editions) == 0 {
		return nil, fmt.Errorf("GetVerse: no editions requested - name at least one of %s", verseTextEditionNames())
	}

	var out []Citation
	for _, edition := range editions {
		info, ok := resolveVerseTextEdition(edition)
		if !ok {
			return nil, fmt.Errorf("GetVerse: %q is not a verse-text edition (%s)", edition, verseTextEditionNames())
		}
		if !info.alignment {
			c, err := canonicalCitation(db, canonicalID, ref, info)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
			continue
		}
		cs, err := alignedCitations(db, canonicalID, ref, info)
		if err != nil {
			return nil, err
		}
		out = append(out, cs...)
	}
	return out, nil
}

func canonicalCitation(db *sql.DB, canonicalID int64, ref Ref, info editionInfo) (Citation, error) {
	var text, native string
	err := db.QueryRow(`
		SELECT text, native_ref FROM verse_text
		WHERE verse_id = ? AND source_id = (SELECT id FROM sources WHERE code = ?)`,
		canonicalID, info.sourceCode).Scan(&text, &native)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return Citation{
			Ref: ref, Edition: info.sourceCode,
			Confidence: ConfidenceFlagged,
			Caveat:     fmt.Sprintf("no %s verse_text row for %s", info.sourceCode, ref),
		}, nil
	case err != nil:
		return Citation{}, fmt.Errorf("canonicalCitation %s: %w", info.sourceCode, err)
	}
	return Citation{
		Ref: ref, Edition: info.sourceCode, Text: text,
		Locator: native, Confidence: ConfidenceHigh,
	}, nil
}

func alignedCitations(db *sql.DB, canonicalID int64, ref Ref, info editionInfo) ([]Citation, error) {
	rows, err := db.Query(`
		SELECT va.edition_verse_id, va.relation, va.confidence
		FROM verse_alignment va
		WHERE va.canonical_verse_id = ? AND va.source_id = (SELECT id FROM sources WHERE code = ?)
		ORDER BY va.id`, canonicalID, info.sourceCode)
	if err != nil {
		return nil, fmt.Errorf("alignedCitations %s: %w", info.sourceCode, err)
	}
	defer rows.Close()

	type aligned struct {
		editionVerseID int64
		relation       string
		confidence     float64
	}
	var pairs []aligned
	for rows.Next() {
		var a aligned
		if err := rows.Scan(&a.editionVerseID, &a.relation, &a.confidence); err != nil {
			return nil, fmt.Errorf("alignedCitations %s scan: %w", info.sourceCode, err)
		}
		pairs = append(pairs, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(pairs) == 0 {
		return []Citation{{
			Ref:        ref,
			Edition:    info.sourceCode,
			Confidence: ConfidenceFlagged,
			Caveat:     noAlignmentCaveat(info.sourceCode, ref),
		}}, nil
	}

	var out []Citation
	for _, a := range pairs {
		var text, native string
		if err := db.QueryRow(`
			SELECT text, native_ref FROM verse_text
			WHERE verse_id = ? AND source_id = (SELECT id FROM sources WHERE code = ?)`,
			a.editionVerseID, info.sourceCode).Scan(&text, &native); err != nil {
			return nil, fmt.Errorf("alignedCitations %s text: %w", info.sourceCode, err)
		}
		c := Citation{Ref: ref, Edition: info.sourceCode, Text: text, Locator: native}
		if a.relation == "exact" {
			c.Confidence = ConfidenceHigh
		} else {
			c.Confidence = ConfidenceFlagged
			c.Caveat = fmt.Sprintf("T4b alignment: %s (confidence %.2f), not a 1:1 verse match", a.relation, a.confidence)
		}
		out = append(out, c)
	}
	return out, nil
}

// GetPassage returns GetVerse's result for every canonical verse in rr, in
// order - one verse's Citations never bleed into the next (verse
// boundaries are preserved, per the Concord spec).
func GetPassage(db *sql.DB, rr RefRange, editions []string) ([]Citation, error) {
	if rr.Start.Book != rr.End.Book {
		return nil, fmt.Errorf("GetPassage: start and end must be the same book, got %s and %s", rr.Start.Book, rr.End.Book)
	}
	refs, err := versesInRange(db, rr)
	if err != nil {
		return nil, err
	}

	var out []Citation
	for _, ref := range refs {
		cs, err := GetVerse(db, ref, editions)
		if err != nil {
			return nil, err
		}
		out = append(out, cs...)
	}
	return out, nil
}

func versesInRange(db *sql.DB, rr RefRange) ([]Ref, error) {
	rows, err := db.Query(`
		SELECT v.chapter, v.verse FROM verses v
		JOIN books b ON b.id = v.book_id
		WHERE v.versification = 'canonical' AND b.code = ?
		ORDER BY v.chapter, v.verse`, rr.Start.Book)
	if err != nil {
		return nil, fmt.Errorf("versesInRange: %w", err)
	}
	defer rows.Close()

	var refs []Ref
	for rows.Next() {
		var ch, v int
		if err := rows.Scan(&ch, &v); err != nil {
			return nil, fmt.Errorf("versesInRange scan: %w", err)
		}
		if before(ch, v, rr.Start.Chapter, rr.Start.Verse) || after(ch, v, rr.End.Chapter, rr.End.Verse) {
			continue
		}
		refs = append(refs, Ref{Book: rr.Start.Book, Chapter: ch, Verse: v})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(refs) == 0 {
		return nil, fmt.Errorf("GetPassage: no canonical verses between %s and %s", rr.Start, rr.End)
	}
	return refs, nil
}

func before(ch, v, refCh, refV int) bool { return ch < refCh || (ch == refCh && v < refV) }
func after(ch, v, refCh, refV int) bool  { return ch > refCh || (ch == refCh && v > refV) }

func sourceFile(db *sql.DB, code string) (string, error) {
	var f string
	if err := db.QueryRow(`SELECT source_file FROM sources WHERE code = ?`, code).Scan(&f); err != nil {
		return "", fmt.Errorf("sourceFile %s: %w", code, err)
	}
	return f, nil
}
