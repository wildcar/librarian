package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Person is someone whose documents the account keeps (ADR-0004).
type Person struct {
	Code      string
	Label     string // shown to the assistant instead of the name
	FullName  string
	Aliases   []string
	BirthDate string // YYYY-MM-DD or ""
	Documents int    // linked documents, filled by Persons
}

// ErrPersonExists is returned when the code is taken.
var ErrPersonExists = errors.New("person already exists")

// AddPerson registers a person.
func (c *Catalog) AddPerson(ctx context.Context, p Person, at time.Time) error {
	if strings.TrimSpace(p.Code) == "" || strings.TrimSpace(p.FullName) == "" {
		return errors.New("a person needs a code and a full name")
	}
	if p.Label == "" {
		p.Label = p.Code
	}
	al, _ := json.Marshal(p.Aliases)
	var bd any
	if p.BirthDate != "" {
		if _, err := time.Parse("2006-01-02", p.BirthDate); err != nil {
			return fmt.Errorf("birth date %q: want YYYY-MM-DD", p.BirthDate)
		}
		bd = p.BirthDate
	}
	_, err := c.db.ExecContext(ctx,
		"INSERT INTO persons (code, label, full_name, aliases, birth_date, created) VALUES (?, ?, ?, ?, ?, ?)",
		p.Code, p.Label, p.FullName, string(al), bd, at.UTC().Format(time.RFC3339Nano))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("%w: %s", ErrPersonExists, p.Code)
	}
	if err != nil {
		return fmt.Errorf("add person %s: %w", p.Code, err)
	}
	return nil
}

// Persons lists the account's persons with their document counts.
func (c *Catalog) Persons(ctx context.Context) ([]Person, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT p.code, p.label, p.full_name, p.aliases, COALESCE(p.birth_date, ''),
		  (SELECT COUNT(*) FROM doc_persons dp WHERE dp.code = p.code)
		FROM persons p ORDER BY p.code`)
	if err != nil {
		return nil, fmt.Errorf("persons: %w", err)
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		var p Person
		var al string
		if err := rows.Scan(&p.Code, &p.Label, &p.FullName, &al, &p.BirthDate, &p.Documents); err != nil {
			return nil, fmt.Errorf("persons: %w", err)
		}
		_ = json.Unmarshal([]byte(al), &p.Aliases)
		out = append(out, p)
	}
	return out, rows.Err()
}

// LinkPerson attaches a derived link (rule, batch) to a document. A link
// made by the owner or an assistant is never replaced.
func (c *Catalog) LinkPerson(ctx context.Context, docID, code, method, reason string) error {
	_, err := c.db.ExecContext(ctx, `
		INSERT INTO doc_persons (doc_id, code, method, reason) VALUES (?, ?, ?, ?)
		ON CONFLICT(doc_id, code) DO UPDATE SET method = excluded.method, reason = excluded.reason
		WHERE doc_persons.method NOT IN ('manual', 'assistant')`, docID, code, method, reason)
	if err != nil {
		return fmt.Errorf("link %s to %s: %w", code, docID, err)
	}
	return nil
}

// DocPersons returns the codes linked to a document.
func (c *Catalog) DocPersons(ctx context.Context, docID string) ([]string, error) {
	rows, err := c.db.QueryContext(ctx, "SELECT code FROM doc_persons WHERE doc_id = ? ORDER BY code", docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// IndexEntry is what the index step needs about one document.
type IndexEntry struct {
	DocID      string
	SHA256     string
	FirstPage  int
	LastPage   int
	Summary    string
	Essential  string
	ModelAttrs []Attr          // read by the model from the summary
	Guessed    map[string]bool // of ModelAttrs, keys the model guessed
}

func (e *IndexEntry) setModelAttrs(js, guessed string) {
	var keys []string
	if json.Unmarshal([]byte(guessed), &keys) == nil {
		for _, k := range keys {
			if e.Guessed == nil {
				e.Guessed = map[string]bool{}
			}
			e.Guessed[k] = true
		}
	}
	var m map[string][]string
	if json.Unmarshal([]byte(js), &m) != nil {
		return
	}
	for k, vs := range m {
		for _, v := range vs {
			e.ModelAttrs = append(e.ModelAttrs, Attr{Key: k, Value: v})
		}
	}
	sort.Slice(e.ModelAttrs, func(i, j int) bool { return e.ModelAttrs[i].String() < e.ModelAttrs[j].String() })
}

// IndexEntries lists every document that has text layers.
func (c *Catalog) IndexEntries(ctx context.Context) ([]IndexEntry, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT d.id, d.sha256, d.first_page, d.last_page, COALESCE(t.summary, ''), COALESCE(t.essential, ''), COALESCE(t.model_attrs, ''), COALESCE(t.model_guessed, '')
		FROM documents d JOIN texts t ON t.doc_id = d.id WHERE t.status IN ('done', 'flagged')
		ORDER BY d.id`)
	if err != nil {
		return nil, fmt.Errorf("index entries: %w", err)
	}
	defer rows.Close()
	var out []IndexEntry
	for rows.Next() {
		var e IndexEntry
		var js, guessed string
		if err := rows.Scan(&e.DocID, &e.SHA256, &e.FirstPage, &e.LastPage, &e.Summary, &e.Essential, &js, &guessed); err != nil {
			return nil, fmt.Errorf("index entries: %w", err)
		}
		e.setModelAttrs(js, guessed)
		out = append(out, e)
	}
	return out, rows.Err()
}

// IndexEntryOf returns the index entry of one document with text layers.
func (c *Catalog) IndexEntryOf(ctx context.Context, docID string) (IndexEntry, error) {
	var e IndexEntry
	var js, guessed string
	err := c.db.QueryRowContext(ctx, `
		SELECT d.id, d.sha256, d.first_page, d.last_page, COALESCE(t.summary, ''), COALESCE(t.essential, ''), COALESCE(t.model_attrs, ''), COALESCE(t.model_guessed, '')
		FROM documents d JOIN texts t ON t.doc_id = d.id WHERE d.id = ? AND t.status IN ('done', 'flagged')`, docID).
		Scan(&e.DocID, &e.SHA256, &e.FirstPage, &e.LastPage, &e.Summary, &e.Essential, &js, &guessed)
	if errors.Is(err, sql.ErrNoRows) {
		return e, fmt.Errorf("%w: %s", ErrNoDocument, docID)
	}
	e.setModelAttrs(js, guessed)
	return e, err
}

// SetDocDate stores the document date and where it came from. date is a full
// YYYY-MM-DD date, the only kind date filters compare; partial is a date
// without a day or a year, kept for reading. Empty values clear them.
func (c *Catalog) SetDocDate(ctx context.Context, docID, date, partial, source string) error {
	var d, p, s any
	if date != "" {
		d = date
	}
	if partial != "" {
		p = partial
	}
	if date != "" || partial != "" {
		s = source
	}
	_, err := c.db.ExecContext(ctx, "UPDATE texts SET doc_date = ?, doc_date_partial = ?, doc_date_source = ? WHERE doc_id = ?",
		d, p, s, docID)
	return err
}

// DocLabels is what a document is called and described by: its title and the
// values of its characteristics, in one line. Search finds a document by
// these words too.
func (c *Catalog) DocLabels(ctx context.Context, docID string) (string, error) {
	var labels string
	err := c.db.QueryRowContext(ctx, labelsOf+" FROM documents d LEFT JOIN texts t ON t.doc_id = d.id WHERE d.id = ?", docID).Scan(&labels)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return labels, err
}

// labelsOf selects a document's labels; it needs the tables d and t.
const labelsOf = `SELECT trim(COALESCE(t.title, '') || ' ' || COALESCE((SELECT group_concat(a.value, ' ')
	FROM (SELECT value FROM doc_attrs WHERE doc_id = d.id ORDER BY key, value) a), ''))`

// IndexText puts a document's searchable text into the full-text index: the
// summary, the essential text and the labels (DocLabels).
func (c *Catalog) IndexText(ctx context.Context, docID, summary, essential, labels string) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM docs_fts WHERE doc_id = ?", docID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO docs_fts (doc_id, summary, essential, labels) VALUES (?, ?, ?, ?)", docID, summary, essential, labels); err != nil {
		return err
	}
	return tx.Commit()
}

// SearchQuery filters documents. Every field is optional.
type SearchQuery struct {
	Text string // words; each matches as a prefix, all must occur
	// AnyWord makes one word of Text enough: for a whole question put as the
	// query (ADR-0009). Short and common words are left out, the documents
	// with the rarest words of the question come first.
	AnyWord  bool
	Person   string // person code
	DateFrom string // YYYY-MM-DD, inclusive
	DateTo   string
	Attrs    []Attr // every one must hold
	Batch    int64  // documents that came in this batch; 0 = any
	// IDs keeps the search to these documents: for an assistant that comes
	// back to the documents an earlier answer rested on.
	IDs []string
	// Missing names characteristics that may be absent: MissingDate,
	// MissingPerson or any characteristic key. With a filter on that
	// characteristic, a document without it also passes; without a filter,
	// only documents lacking it pass.
	Missing []string
	Offset  int
	Limit   int // 1..50, 20 by default
	// Vector is Text as a vector of the model VectorModel. With it, documents
	// close in meaning join those found by words (ADR-0009); without it the
	// search is by words only.
	Vector      []float32
	VectorModel string
}

// Characteristics of their own; every other name is a characteristic key.
const (
	MissingDate   = "date"
	MissingPerson = "person"
)

// Hit is one search result: metadata and the de-identified summary only.
type Hit struct {
	DocID   string
	Date    string
	Partial string // a date without a day or a year, when there is no full one
	Persons []string
	Pages   int
	Summary string
	Title   string // "" until made
	Attrs   map[string][]string
	Guessed []string // of Attrs, "key=value" the model guessed from the content
	Batches []int64
	Review  []string // what the owner still has to check; empty when nothing
}

// The tables a search reads and its orders: the newest document first, or the
// best match by words (bm25: the labels weigh most, then the summary, then
// the essential text).
const (
	docsFrom = "documents d JOIN texts t ON t.doc_id = d.id"
	byDate   = "COALESCE(t.doc_date, '') DESC, d.id"
	byWords  = "bm25(docs_fts, 0.0, 2.0, 1.0, 4.0), " + byDate
)

// Search finds documents and counts all that match, so a caller can page
// through every one of them. Without words it lists them, the newest first;
// with words see searchAsked. It never returns source paths or the essential text.
func (c *Catalog) Search(ctx context.Context, q SearchQuery) ([]Hit, int, error) {
	where, args := q.filters()
	m := ftsQuery(q.Text, q.AnyWord)
	asked := strings.TrimSpace(q.Text) != ""
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 50)
	offset := max(q.Offset, 0)
	if asked {
		// A question of common words only finds nothing by words, not everything.
		return c.searchAsked(ctx, q, m, where, args, limit, offset)
	}
	cond := " FROM " + docsFrom + " WHERE " + strings.Join(where, " AND ")
	var total int
	if err := c.db.QueryRowContext(ctx, "SELECT COUNT(*)"+cond, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("search: %w", err)
	}
	out, err := c.hits(ctx, cond+" ORDER BY "+byDate+fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset), args)
	return out, total, err
}

// filters are the query's conditions other than its words: only readable
// documents, then the person, the dates, the characteristics and the batch.
func (q SearchQuery) filters() (where []string, args []any) {
	missing := map[string]bool{}
	for _, m := range q.Missing {
		if k := AttrKey(m); k != "" {
			missing[k] = true
		}
	}
	where = []string{"t.status IN ('done', 'flagged')"}
	const noPerson = "NOT EXISTS (SELECT 1 FROM doc_persons dp WHERE dp.doc_id = d.id)"
	switch {
	case q.Person != "" && missing[MissingPerson]:
		where = append(where, "(d.id IN (SELECT doc_id FROM doc_persons WHERE code = ?) OR "+noPerson+")")
		args = append(args, q.Person)
	case q.Person != "":
		where = append(where, "d.id IN (SELECT doc_id FROM doc_persons WHERE code = ?)")
		args = append(args, q.Person)
	case missing[MissingPerson]:
		where = append(where, noPerson)
	}

	var dates []string
	if q.DateFrom != "" {
		dates = append(dates, "t.doc_date >= ?")
		args = append(args, q.DateFrom)
	}
	if q.DateTo != "" {
		dates = append(dates, "t.doc_date <= ?")
		args = append(args, q.DateTo)
	}
	const noDate = "COALESCE(t.doc_date, '') = ''"
	switch {
	case len(dates) > 0 && missing[MissingDate]:
		where = append(where, "("+strings.Join(dates, " AND ")+" OR "+noDate+")")
	case len(dates) > 0:
		where = append(where, dates...)
	case missing[MissingDate]:
		where = append(where, noDate)
	}

	// Characteristics: grouped by key, so "missing" can widen one key's filter.
	byKey := map[string][]string{}
	for _, a := range q.Attrs {
		k := AttrKey(a.Key)
		byKey[k] = append(byKey[k], a.Value)
	}
	for k, vs := range byKey {
		var all []string
		for _, v := range vs {
			all = append(all, "d.id IN (SELECT doc_id FROM doc_attrs WHERE key = ? AND value = ?)")
			args = append(args, k, v)
		}
		c := strings.Join(all, " AND ")
		if missing[k] {
			c = "(" + c + " OR d.id NOT IN (SELECT doc_id FROM doc_attrs WHERE key = ?))"
			args = append(args, k)
		}
		where = append(where, c)
	}
	for k := range missing {
		if k == MissingDate || k == MissingPerson || byKey[k] != nil {
			continue
		}
		where = append(where, "d.id NOT IN (SELECT doc_id FROM doc_attrs WHERE key = ?)")
		args = append(args, k)
	}
	if q.Batch != 0 {
		where = append(where, "d.sha256 IN (SELECT sha256 FROM batch_originals WHERE batch_id = ?)")
		args = append(args, q.Batch)
	}
	if len(q.IDs) > 0 {
		where = append(where, "d.id IN (?"+strings.Repeat(", ?", len(q.IDs)-1)+")")
		for _, id := range q.IDs {
			args = append(args, id)
		}
	}

	return where, args
}

// hits reads the documents a query ("FROM ... WHERE ...", with its order and
// page) selects, each with its persons, characteristics, batches and checks.
func (c *Catalog) hits(ctx context.Context, tail string, args []any) ([]Hit, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT d.id, COALESCE(t.doc_date, ''), COALESCE(t.doc_date_partial, ''), d.last_page - d.first_page + 1, COALESCE(t.summary, ''), COALESCE(t.title, '')`+tail, args...)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.DocID, &h.Date, &h.Partial, &h.Pages, &h.Summary, &h.Title); err != nil {
			return nil, fmt.Errorf("search: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close() // one connection: the lookups below need it
	for i := range out {
		if out[i].Persons, err = c.DocPersons(ctx, out[i].DocID); err != nil {
			return nil, err
		}
		if out[i].Attrs, err = c.DocAttrs(ctx, out[i].DocID); err != nil {
			return nil, err
		}
		if out[i].Guessed, err = c.DocGuesses(ctx, out[i].DocID); err != nil {
			return nil, err
		}
		if out[i].Batches, err = c.DocBatches(ctx, out[i].DocID); err != nil {
			return nil, err
		}
		if out[i].Review, err = c.DocReview(ctx, out[i].DocID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DocReview says what the owner still has to check in a document: a split
// the rules disputed, a person in the text
// other than the batch's, an assistant's refinement not yet confirmed, a
// creation date the text did not confirm, failed summary checks.
// The reasons name the kind of problem only, never the text that caused it,
// because a leak check's hit is the very personal data it caught.
func (c *Catalog) DocReview(ctx context.Context, docID string) ([]string, error) {
	items, err := c.DocReviewItems(ctx, docID)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Text
	}
	return out, nil
}

// What the owner can settle about a review item without editing the document.
const (
	FixSplit     = "split"     // the boundaries hold
	FixAssistant = "assistant" // accept or revert the assistant's refinements
	FixSummary   = "summary"   // accept the summary, or have it made again
)

// RedoReason is the review item of a document whose layers are made again.
const RedoReason = "резюме: делается заново"

// ReviewItem is one open check of a document.
type ReviewItem struct {
	Text string
	Fix  string // FixSplit, FixAssistant, FixSummary; "" when settled by editing the document
}

// DocReviewItems is DocReview with what the owner can do about each item.
func (c *Catalog) DocReviewItems(ctx context.Context, docID string) ([]ReviewItem, error) {
	var out []ReviewItem
	var split, status, flags sql.NullString
	var redo sql.NullBool
	err := c.db.QueryRowContext(ctx, `
		SELECT CASE WHEN s.confirmed IS NULL THEN s.status END,
		  CASE WHEN t.summary_confirmed IS NULL THEN t.status END, t.flags, t.redo FROM documents d
		LEFT JOIN split s ON s.sha256 = d.sha256
		LEFT JOIN texts t ON t.doc_id = d.id
		WHERE d.id = ?`, docID).Scan(&split, &status, &flags, &redo)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("review %s: %w", docID, err)
	}
	if split.String == SplitReview {
		out = append(out, ReviewItem{Text: "разбивка: границы документа не подтверждены", Fix: FixSplit})
	}
	// A rejected model date matters only while the owner has not dated the document.
	var dateStatus sql.NullString
	err = c.db.QueryRowContext(ctx, `SELECT status FROM doc_dates WHERE doc_id = ?
		AND doc_id NOT IN (SELECT doc_id FROM doc_manual_dates)`, docID).Scan(&dateStatus)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("review %s: %w", docID, err)
	}
	var stray int
	err = c.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM doc_persons WHERE doc_id = ? AND method = 'rule'
		AND EXISTS (SELECT 1 FROM doc_persons WHERE doc_id = ? AND method = 'batch')`, docID, docID).Scan(&stray)
	if err != nil {
		return nil, fmt.Errorf("review %s: %w", docID, err)
	}
	if stray > 0 {
		out = append(out, ReviewItem{Text: "человек: в тексте найден не тот человек, что указан у пачки"})
	}
	assisted, err := c.HasAssistantChanges(ctx, docID)
	if err != nil {
		return nil, fmt.Errorf("review %s: %w", docID, err)
	}
	if assisted {
		out = append(out, ReviewItem{Text: "правка ассистента: владелец ещё не подтвердил", Fix: FixAssistant})
	}
	if dateStatus.String == DateRejected {
		out = append(out, ReviewItem{Text: "дата: названная моделью дата не подтвердилась текстом"})
	}
	if redo.Bool {
		out = append(out, ReviewItem{Text: RedoReason})
		return out, nil
	}
	if status.String == TextsFlagged {
		seen := map[string]bool{}
		for _, f := range strings.Split(flags.String, "; ") {
			r := summaryReason(f)
			if !seen[r] {
				seen[r] = true
				// One pair of buttons settles every summary reason.
				fix := FixSummary
				if len(seen) > 1 {
					fix = ""
				}
				out = append(out, ReviewItem{Text: r, Fix: fix})
			}
		}
	}
	return out, nil
}

// summaryReason turns a stored summary flag (internal/layers) into its kind.
func summaryReason(flag string) string {
	switch {
	case strings.HasPrefix(flag, "утечка"):
		return "резюме: возможны персональные данные"
	case strings.HasPrefix(flag, "нет в тексте"):
		return "резюме: число или дата, которых нет в документе"
	case strings.HasPrefix(flag, "пустое резюме"):
		return "резюме: пустое"
	default:
		return "резюме: проверка не прошла"
	}
}

// ftsQuery turns free words into an FTS5 query: every word must occur, as a
// prefix of a shortened stem, so Russian endings do not stop a match
// ("кардиологу" finds "кардиолог"). Other characters are dropped, so user
// input can never form FTS syntax. With anyWord one word is enough, and the
// words that say nothing about a document (short ones, question words) are
// left out.
func ftsQuery(text string, anyWord bool) string {
	var terms []string
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		r := []rune(w)
		if anyWord && (len(r) < 4 || commonWords[w]) && !isNumber(w) {
			continue
		}
		if len(r) > 5 {
			r = r[:max(4, len(r)-2)]
		}
		if len(r) >= 2 {
			terms = append(terms, `"`+string(r)+`"*`)
		}
	}
	if anyWord {
		return strings.Join(terms, " OR ")
	}
	return strings.Join(terms, " AND ")
}

func isNumber(w string) bool {
	for _, r := range w {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return len(w) >= 2
}

// commonWords are words of a question that every text holds; with AnyWord
// they would match everything.
var commonWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`когда какой какая какое какие какого каком какую каких сколько который которая
		которые можно нужно надо меня тебя тебе него неё ними него если чтобы этот этого этой этом эту эти этих
		того тоже также пожалуйста скажи подскажи напомни расскажи покажи найди посмотри было были была будет
		будут есть очень после перед через между около ещё еще уже только даже либо зачем почему куда откуда
		там здесь сейчас потом тогда всегда никогда может могу можешь хочу хочешь надо мной свой своя свои
		своё мной тобой наш наша наши ваш ваша ваши что-то чего чему кому кого чём`) {
		m[w] = true
	}
	return m
}()

// DocDateOf returns a document's full date, its partial date and their source.
func (c *Catalog) DocDateOf(ctx context.Context, docID string) (date, partial, source string, err error) {
	var d, p, s sql.NullString
	err = c.db.QueryRowContext(ctx, "SELECT doc_date, doc_date_partial, doc_date_source FROM texts WHERE doc_id = ?", docID).
		Scan(&d, &p, &s)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", nil
	}
	return d.String, p.String, s.String, err
}

// Unlinked counts documents with text layers but no person.
func (c *Catalog) Unlinked(ctx context.Context) (int, error) {
	var n int
	err := c.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM texts t WHERE t.status IN ('done', 'flagged')
		AND NOT EXISTS (SELECT 1 FROM doc_persons dp WHERE dp.doc_id = t.doc_id)`).Scan(&n)
	return n, err
}
