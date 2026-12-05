// Package catalog is an account's SQLite catalog of originals and the places
// they were seen.
//
// One catalog belongs to exactly one account (ADR-0004). Originals of folder
// and link sources are not copied (ADR-0005): the catalog keeps their content
// hash and every source URI, so an original can be fetched and checked later.
package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// schema is applied step by step; PRAGMA user_version records the last step.
var schema = []string{
	`CREATE TABLE originals (
		sha256     TEXT PRIMARY KEY,
		size       INTEGER NOT NULL,
		mime       TEXT NOT NULL,
		first_seen TEXT NOT NULL
	);
	CREATE TABLE sources (
		uri        TEXT PRIMARY KEY,
		sha256     TEXT NOT NULL REFERENCES originals(sha256),
		size       INTEGER NOT NULL,
		mtime      TEXT NOT NULL,
		ext_mime   TEXT NOT NULL,
		first_seen TEXT NOT NULL,
		last_seen  TEXT NOT NULL,
		missing    INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX sources_sha256 ON sources(sha256);
	CREATE TABLE intake_runs (
		id        INTEGER PRIMARY KEY,
		root      TEXT NOT NULL,
		started   TEXT NOT NULL,
		finished  TEXT,
		files     INTEGER NOT NULL DEFAULT 0,
		hashed    INTEGER NOT NULL DEFAULT 0,
		new_files INTEGER NOT NULL DEFAULT 0,
		errors    INTEGER NOT NULL DEFAULT 0
	);`,
	// 2: verbatim text per page (ADR-0002, ADR-0005) and extraction state.
	`CREATE TABLE pages (
		sha256   TEXT NOT NULL REFERENCES originals(sha256),
		page     INTEGER NOT NULL,
		method   TEXT NOT NULL,            -- text-layer | ocr
		engine   TEXT NOT NULL,            -- pdftotext, or the model that answered
		text     TEXT NOT NULL,
		cost_usd REAL NOT NULL DEFAULT 0,
		pipeline INTEGER NOT NULL,
		created  TEXT NOT NULL,
		PRIMARY KEY (sha256, page)
	);
	CREATE TABLE extraction (
		sha256  TEXT PRIMARY KEY REFERENCES originals(sha256),
		pages   INTEGER,
		status  TEXT NOT NULL,             -- done | error | unsupported
		error   TEXT,
		updated TEXT NOT NULL
	);`,
	// 3: the second, independent reading of OCR pages (ADR-0002). Retired by
	// ADR-0009: the columns of 3 and 4 and pages.confirmed of 19 stay in old
	// catalogs, nothing reads or writes them.
	`ALTER TABLE pages ADD COLUMN check_engine  TEXT;     -- tesseract; NULL = not checked yet
	ALTER TABLE pages ADD COLUMN check_text    TEXT;
	ALTER TABLE pages ADD COLUMN check_words   INTEGER;  -- confident words of the second reading
	ALTER TABLE pages ADD COLUMN check_matched INTEGER;  -- of them, found in the primary text
	ALTER TABLE pages ADD COLUMN check_missing TEXT;     -- confident words not found, space-separated
	ALTER TABLE pages ADD COLUMN flagged       INTEGER NOT NULL DEFAULT 0;`,
	// 4: longest run of consecutive confident words missing from the primary text.
	`ALTER TABLE pages ADD COLUMN check_run INTEGER;`,
	// 5: documents cut out of originals (ADR-0003) and the split state.
	`CREATE TABLE documents (
		id         TEXT PRIMARY KEY,         -- <sha256[:16]>-<first page>: stable while the cut holds
		sha256     TEXT NOT NULL REFERENCES originals(sha256),
		first_page INTEGER NOT NULL,
		last_page  INTEGER NOT NULL,
		created    TEXT NOT NULL
	);
	CREATE INDEX documents_sha256 ON documents(sha256);
	CREATE TABLE split (
		sha256        TEXT PRIMARY KEY REFERENCES originals(sha256),
		status        TEXT NOT NULL,        -- done | review | error
		method        TEXT NOT NULL,        -- single | model
		engine        TEXT NOT NULL,        -- the model that answered, or "-"
		cost_usd      REAL NOT NULL DEFAULT 0,
		disagreements TEXT,                 -- strong rules the model contradicted
		error         TEXT,
		pipeline      INTEGER NOT NULL,
		updated       TEXT NOT NULL
	);`,
	// 6: text layers per document (ADR-0005).
	`CREATE TABLE texts (
		doc_id              TEXT PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE,
		status              TEXT NOT NULL,   -- done | flagged | error
		essential           TEXT,
		summary             TEXT,            -- de-identified
		removed             TEXT,            -- JSON: lines the essential text left out
		restored_repeats    INTEGER NOT NULL DEFAULT 0,
		restored_suspicious INTEGER NOT NULL DEFAULT 0,
		flags               TEXT,            -- failed summary checks after the retry
		error               TEXT,
		model               TEXT NOT NULL,
		cost_usd            REAL NOT NULL DEFAULT 0,
		pipeline            INTEGER NOT NULL,
		updated             TEXT NOT NULL
	);`,
	// 7: persons of the account, links to documents, document dates and the
	// full-text index the MCP search runs on (ADR-0004).
	`CREATE TABLE persons (
		code       TEXT PRIMARY KEY,         -- short code used in file names, e.g. ЕБВ
		label      TEXT NOT NULL,            -- what the assistant sees, e.g. "Папа"
		full_name  TEXT NOT NULL,
		aliases    TEXT NOT NULL DEFAULT '[]', -- JSON: spellings found in documents
		birth_date TEXT,                     -- YYYY-MM-DD
		created    TEXT NOT NULL
	);
	CREATE TABLE doc_persons (
		doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
		code   TEXT NOT NULL REFERENCES persons(code) ON DELETE CASCADE,
		method TEXT NOT NULL,                -- rule | manual
		reason TEXT NOT NULL,
		PRIMARY KEY (doc_id, code)
	);
	ALTER TABLE texts ADD COLUMN doc_date TEXT;          -- YYYY-MM-DD
	ALTER TABLE texts ADD COLUMN doc_date_source TEXT;   -- where the date came from
	CREATE VIRTUAL TABLE docs_fts USING fts5(doc_id UNINDEXED, summary, essential,
		tokenize = 'unicode61 remove_diacritics 2');`,
	// 8: the creation date a model read from the document, with the quote it
	// read it from (SPEC 8); a date without a day or a year is kept as such.
	`CREATE TABLE doc_dates (
		doc_id   TEXT PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE,
		status   TEXT NOT NULL,              -- done | none | rejected | error
		date     TEXT,                       -- YYYY-MM-DD, YYYY-MM, YYYY or --MM-DD
		basis    TEXT,                       -- stated | event
		quote    TEXT,                       -- the fragment holding the date, as in the text
		reason   TEXT,                       -- why an answer was rejected, or the error
		model    TEXT NOT NULL,
		cost_usd REAL NOT NULL DEFAULT 0,
		pipeline INTEGER NOT NULL,
		updated  TEXT NOT NULL
	);
	ALTER TABLE texts ADD COLUMN doc_date_partial TEXT;  -- YYYY-MM, YYYY or --MM-DD when no full date`,
	// 9: batches — what came in together, with the persons and characteristics
	// the owner gave it — and document characteristics (ADR-0006). Intake runs
	// that brought new originals become batches with the same id.
	`CREATE TABLE batches (
		id      INTEGER PRIMARY KEY,
		kind    TEXT NOT NULL,               -- folder | upload | link
		root    TEXT,                        -- the folder or link it came from
		label   TEXT,
		created TEXT NOT NULL
	);
	CREATE TABLE batch_originals (
		batch_id INTEGER NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
		sha256   TEXT NOT NULL REFERENCES originals(sha256),
		PRIMARY KEY (batch_id, sha256)
	);
	CREATE INDEX batch_originals_sha256 ON batch_originals(sha256);
	CREATE TABLE batch_persons (
		batch_id INTEGER NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
		code     TEXT NOT NULL REFERENCES persons(code) ON DELETE CASCADE,
		PRIMARY KEY (batch_id, code)
	);
	CREATE TABLE batch_attrs (
		batch_id INTEGER NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
		key      TEXT NOT NULL,              -- lower-cased, trimmed
		value    TEXT NOT NULL,
		PRIMARY KEY (batch_id, key, value)
	);
	CREATE TABLE doc_attrs (
		doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
		key    TEXT NOT NULL,
		value  TEXT NOT NULL,
		source TEXT NOT NULL,                -- batch:<id> | manual | assistant | model
		PRIMARY KEY (doc_id, key, value)
	);
	CREATE INDEX doc_attrs_key ON doc_attrs(key, value);
	INSERT INTO batches (id, kind, root, created)
		SELECT id, 'folder', root, started FROM intake_runs WHERE new_files > 0;
	INSERT INTO batch_originals (batch_id, sha256)
		SELECT r.id, o.sha256 FROM intake_runs r JOIN originals o
		ON o.first_seen >= r.started AND o.first_seen <= COALESCE(r.finished, r.started)
		WHERE r.new_files > 0;`,
	// 10: the owner's refinements of one document: what must not be derived
	// for it again, and its date. Manual links and characteristics live in
	// doc_persons (method manual) and doc_attrs (source manual).
	`CREATE TABLE doc_rejected (
		doc_id  TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
		kind    TEXT NOT NULL,               -- person | attr
		key     TEXT NOT NULL,               -- person code, or characteristic key
		value   TEXT NOT NULL DEFAULT '',    -- characteristic value; '' = every value of the key
		created TEXT NOT NULL,
		PRIMARY KEY (doc_id, kind, key, value)
	);
	CREATE TABLE doc_manual_dates (
		doc_id  TEXT PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE,
		date    TEXT NOT NULL,               -- YYYY-MM-DD, YYYY-MM, YYYY, --MM-DD; '' = the document has no date
		created TEXT NOT NULL
	);`,
	// 11: refinements made by an assistant over MCP are kept apart from the
	// owner's (method/source "assistant", origin), and every refinement is logged.
	`ALTER TABLE doc_rejected ADD COLUMN origin TEXT NOT NULL DEFAULT 'owner';      -- owner | assistant
	ALTER TABLE doc_manual_dates ADD COLUMN origin TEXT NOT NULL DEFAULT 'owner';
	CREATE TABLE doc_changes (
		id     INTEGER PRIMARY KEY,
		doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
		origin TEXT NOT NULL,                -- owner | assistant
		change TEXT NOT NULL,                -- JSON of the DocChange
		reason TEXT NOT NULL DEFAULT '',     -- why, in the words of whoever made it
		at     TEXT NOT NULL
	);
	CREATE INDEX doc_changes_doc ON doc_changes(doc_id);`,
	// 12: which assistant made a refinement (ADR-0007): the OAuth client's
	// name and host, or the account token.
	`ALTER TABLE doc_changes ADD COLUMN actor TEXT NOT NULL DEFAULT '';`,
	// 13: plain text files are read now: those set aside as unsupported go
	// back to extraction. An uploaded file keeps the name it was sent with;
	// a folder file's name is its path's.
	`DELETE FROM extraction WHERE status = 'unsupported'
		AND sha256 IN (SELECT sha256 FROM originals WHERE mime = 'text/plain');
	ALTER TABLE sources ADD COLUMN name TEXT;`,
	// 14: a short title made from the summary for lists; NULL until made,
	// and again when the summary changes.
	`ALTER TABLE texts ADD COLUMN title TEXT;`,
	// 15: characteristics the model reads from the summary with the title
	// (JSON key → values); every document is described again to get them.
	`ALTER TABLE texts ADD COLUMN model_attrs TEXT;
	UPDATE texts SET title = NULL;`,
	// 16: the author's specialty is read from the essential text too, so
	// every document is described again.
	`UPDATE texts SET title = NULL;`,
	// 17: the model may guess a specialty from the content; which keys are
	// guesses (JSON list). Every document is described again.
	`ALTER TABLE texts ADD COLUMN model_guessed TEXT;
	UPDATE texts SET title = NULL;`,
	// 18: standard names for diagnostic specialties; a guess stays out of the
	// title. Every document is described again.
	`UPDATE texts SET title = NULL;`,
	// 19: the owner confirmed a disputed split (or, until ADR-0009, a doubted page reading);
	// a new split or reading clears it.
	`ALTER TABLE split ADD COLUMN confirmed TEXT;
	ALTER TABLE pages ADD COLUMN confirmed TEXT;`,
	// 20: the owner accepted a flagged summary, or asked for the text layers
	// to be made again; new layers clear both.
	`ALTER TABLE texts ADD COLUMN summary_confirmed TEXT;
	ALTER TABLE texts ADD COLUMN redo INTEGER NOT NULL DEFAULT 0;`,
	// 21: Word and Excel files are read now: those set aside go back to
	// extraction.
	`DELETE FROM extraction WHERE status = 'unsupported' AND sha256 IN (SELECT sha256 FROM originals WHERE mime IN (
		'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
		'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
		'application/msword', 'application/vnd.ms-excel'));`,
	// 22: Russian in Word 6 and 95 files was read as cp1252: old .doc files
	// are read again, their documents get new text layers and dates.
	`DELETE FROM extraction WHERE sha256 IN (SELECT sha256 FROM originals WHERE mime = 'application/msword');
	UPDATE texts SET redo = 1 WHERE doc_id IN (SELECT d.id FROM documents d
		JOIN originals o ON o.sha256 = d.sha256 WHERE o.mime = 'application/msword');
	DELETE FROM doc_dates WHERE doc_id IN (SELECT d.id FROM documents d
		JOIN originals o ON o.sha256 = d.sha256 WHERE o.mime = 'application/msword');`,
	// 23: an assistant sends files and links over MCP (add_document): the
	// batch keeps which assistant and the user's words.
	`ALTER TABLE batches ADD COLUMN actor TEXT;
	ALTER TABLE batches ADD COLUMN reason TEXT;`,
	// 24: the library keeps every original (ADR-0008). A source marked kept is
	// the library's own copy in the account's store, files/<sha[:2]>/<sha><ext>;
	// uploads and files fetched from links were kept there from the start.
	`ALTER TABLE sources ADD COLUMN kept INTEGER NOT NULL DEFAULT 0;
	UPDATE sources SET kept = 1 WHERE uri LIKE '%/files/' || substr(sha256, 1, 2) || '/' || sha256 || '%';`,
	// 25: the owner deletes documents in the web (ADR-0008). A deleted piece
	// of an original that stays is remembered by its pages, a deleted
	// original by its content, so neither a new split nor a folder that
	// still holds the file brings it back.
	`CREATE TABLE removed_documents (
		sha256     TEXT NOT NULL,
		first_page INTEGER NOT NULL,
		last_page  INTEGER NOT NULL,
		removed    TEXT NOT NULL,
		PRIMARY KEY (sha256, first_page, last_page)
	);
	CREATE TABLE removed_originals (
		sha256  TEXT PRIMARY KEY,
		removed TEXT NOT NULL
	);`,
	// 26: search by meaning (ADR-0009). A document's summary and the pieces of
	// its essential text as vectors of a local embedding model; source is a
	// hash of the text they were made from, so a changed text is seen.
	`CREATE TABLE doc_vectors (
		doc_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
		piece  INTEGER NOT NULL,
		model  TEXT NOT NULL,
		source TEXT NOT NULL,
		vector BLOB NOT NULL,            -- float32 little-endian, normalised
		PRIMARY KEY (doc_id, piece)
	);`,
	// 27: a document is found by its title and its characteristics too. A
	// question about a gastroenterologist did not find the papers whose
	// specialty is "гастроэнтеролог": the word was in no text, only in the
	// characteristic (owner, 2026-12-05). The index is made again with a
	// third column and filled from what is known.
	`DROP TABLE docs_fts;
	CREATE VIRTUAL TABLE docs_fts USING fts5(doc_id UNINDEXED, summary, essential, labels,
		tokenize = 'unicode61 remove_diacritics 2');
	INSERT INTO docs_fts (doc_id, summary, essential, labels)
		SELECT t.doc_id, COALESCE(t.summary, ''), COALESCE(t.essential, ''),
			trim(COALESCE(t.title, '') || ' ' || COALESCE((SELECT group_concat(a.value, ' ')
				FROM doc_attrs a WHERE a.doc_id = t.doc_id), ''))
		FROM texts t WHERE t.status IN ('done', 'flagged');`,
}

// Catalog is an open account catalog.
type Catalog struct {
	db *sql.DB
}

// Open opens (and creates or migrates) the catalog at path.
func Open(path string) (*Catalog, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open catalog: %w", err)
	}
	db.SetMaxOpenConns(1) // one writer; SQLite serialises anyway
	c := &Catalog{db: db}
	if err := c.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return c, nil
}

// Close closes the catalog.
func (c *Catalog) Close() error { return c.db.Close() }

func (c *Catalog) migrate(ctx context.Context) error {
	var v int
	if err := c.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	for i := v; i < len(schema); i++ {
		tx, err := c.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("migrate to %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, schema[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrate to %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrate to %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migrate to %d: %w", i+1, err)
		}
	}
	return nil
}

// Source is what the catalog remembers about one place an original was seen.
type Source struct {
	URI    string
	SHA256 string
	Size   int64
	MTime  time.Time
}

// LookupSource returns the stored source for uri, or nil if it is unknown.
func (c *Catalog) LookupSource(ctx context.Context, uri string) (*Source, error) {
	var s Source
	var mtime string
	err := c.db.QueryRowContext(ctx,
		"SELECT uri, sha256, size, mtime FROM sources WHERE uri = ?", uri).
		Scan(&s.URI, &s.SHA256, &s.Size, &mtime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lookup source: %w", err)
	}
	s.MTime, err = time.Parse(time.RFC3339Nano, mtime)
	if err != nil {
		return nil, fmt.Errorf("lookup source %s: bad mtime: %w", uri, err)
	}
	return &s, nil
}

// Seen is one observation of a file during intake.
type Seen struct {
	URI     string
	SHA256  string
	Size    int64
	MTime   time.Time
	MIME    string // by content
	ExtMIME string // by file extension, may be empty
	Name    string // the name a kept file came with; "" for a folder file
	Kept    bool   // the library's own copy in the account's store
	At      time.Time
}

// RecordSeen stores an observation. It reports whether the original (by
// content) was new to the account.
func (c *Catalog) RecordSeen(ctx context.Context, s Seen) (newOriginal bool, err error) {
	at := s.At.UTC().Format(time.RFC3339Nano)
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("record %s: %w", s.URI, err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO originals (sha256, size, mime, first_seen) VALUES (?, ?, ?, ?)
		 ON CONFLICT(sha256) DO NOTHING`, s.SHA256, s.Size, s.MIME, at)
	if err != nil {
		return false, fmt.Errorf("record original %s: %w", s.URI, err)
	}
	n, _ := res.RowsAffected()
	// Recording a file the owner once deleted is the owner sending it again
	// (folder intake asks Removed first and does not get here).
	if _, err := tx.ExecContext(ctx, "DELETE FROM removed_originals WHERE sha256 = ?", s.SHA256); err != nil {
		return false, fmt.Errorf("record original %s: %w", s.URI, err)
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sources (uri, sha256, size, mtime, ext_mime, first_seen, last_seen, missing, name, kept)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, NULLIF(?, ''), ?)
		 ON CONFLICT(uri) DO UPDATE SET sha256 = excluded.sha256, size = excluded.size,
		   mtime = excluded.mtime, ext_mime = excluded.ext_mime,
		   last_seen = excluded.last_seen, missing = 0, name = COALESCE(excluded.name, name),
		   kept = excluded.kept`,
		s.URI, s.SHA256, s.Size, s.MTime.UTC().Format(time.RFC3339Nano), s.ExtMIME, at, at, s.Name, s.Kept)
	if err != nil {
		return false, fmt.Errorf("record source %s: %w", s.URI, err)
	}
	return n == 1, tx.Commit()
}

// KeptCopy returns the URI of the library's own copy of an original, or ""
// when the store has none.
func (c *Catalog) KeptCopy(ctx context.Context, sha string) (string, error) {
	var uri string
	err := c.db.QueryRowContext(ctx,
		"SELECT uri FROM sources WHERE sha256 = ? AND kept = 1 AND missing = 0 ORDER BY first_seen LIMIT 1", sha).Scan(&uri)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("kept copy %s: %w", sha[:12], err)
	}
	return uri, nil
}

// TouchSource marks an unchanged source as seen again.
func (c *Catalog) TouchSource(ctx context.Context, uri string, at time.Time) error {
	_, err := c.db.ExecContext(ctx, "UPDATE sources SET last_seen = ?, missing = 0 WHERE uri = ?",
		at.UTC().Format(time.RFC3339Nano), uri)
	if err != nil {
		return fmt.Errorf("touch source %s: %w", uri, err)
	}
	return nil
}

// MarkMissing flags sources under prefix that were not seen since `since`.
// It returns how many were flagged. Nothing is deleted: the catalog remembers
// what it once saw.
func (c *Catalog) MarkMissing(ctx context.Context, prefix string, since time.Time) (int64, error) {
	res, err := c.db.ExecContext(ctx,
		"UPDATE sources SET missing = 1 WHERE uri LIKE ? ESCAPE '\\' AND last_seen < ? AND missing = 0",
		escapeLike(prefix)+"%", since.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, fmt.Errorf("mark missing: %w", err)
	}
	return res.RowsAffected()
}

func escapeLike(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '%' || r == '_' || r == '\\' {
			out = append(out, '\\')
		}
		out = append(out, r)
	}
	return string(out)
}

// Run is the record of one intake run.
type Run struct {
	ID                              int64
	Root                            string
	Started, Finished               time.Time
	Files, Hashed, NewFiles, Errors int
}

// StartRun opens a run record.
func (c *Catalog) StartRun(ctx context.Context, root string, at time.Time) (int64, error) {
	res, err := c.db.ExecContext(ctx, "INSERT INTO intake_runs (root, started) VALUES (?, ?)",
		root, at.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, fmt.Errorf("start run: %w", err)
	}
	return res.LastInsertId()
}

// FinishRun closes a run record with its counters.
func (c *Catalog) FinishRun(ctx context.Context, r Run) error {
	_, err := c.db.ExecContext(ctx,
		"UPDATE intake_runs SET finished = ?, files = ?, hashed = ?, new_files = ?, errors = ? WHERE id = ?",
		r.Finished.UTC().Format(time.RFC3339Nano), r.Files, r.Hashed, r.NewFiles, r.Errors, r.ID)
	if err != nil {
		return fmt.Errorf("finish run: %w", err)
	}
	return nil
}

// Duplicate is an original seen in more than one place.
type Duplicate struct {
	SHA256 string
	Size   int64
	MIME   string
	URIs   []string
}

// Duplicates lists originals found in more than one place, largest first.
// The library's own copy is not a place the owner keeps a file in.
func (c *Catalog) Duplicates(ctx context.Context) ([]Duplicate, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT o.sha256, o.size, o.mime, s.uri
		FROM originals o JOIN sources s ON s.sha256 = o.sha256
		WHERE s.missing = 0 AND s.kept = 0 AND o.sha256 IN (
			SELECT sha256 FROM sources WHERE missing = 0 AND kept = 0 GROUP BY sha256 HAVING COUNT(*) > 1)
		ORDER BY o.size DESC, o.sha256, s.uri`)
	if err != nil {
		return nil, fmt.Errorf("duplicates: %w", err)
	}
	defer rows.Close()
	var out []Duplicate
	for rows.Next() {
		var sha, mime, uri string
		var size int64
		if err := rows.Scan(&sha, &size, &mime, &uri); err != nil {
			return nil, fmt.Errorf("duplicates: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].SHA256 != sha {
			out = append(out, Duplicate{SHA256: sha, Size: size, MIME: mime})
		}
		out[len(out)-1].URIs = append(out[len(out)-1].URIs, uri)
	}
	return out, rows.Err()
}

// Stats summarises the catalog.
type Stats struct {
	Originals, Sources, Missing int
	Bytes                       int64
	ByMIME                      map[string]int
}

// Stats counts originals, sources and types.
func (c *Catalog) Stats(ctx context.Context) (Stats, error) {
	st := Stats{ByMIME: map[string]int{}}
	err := c.db.QueryRowContext(ctx,
		"SELECT COUNT(*), COALESCE(SUM(size), 0) FROM originals").Scan(&st.Originals, &st.Bytes)
	if err != nil {
		return st, fmt.Errorf("stats: %w", err)
	}
	err = c.db.QueryRowContext(ctx,
		"SELECT COUNT(*), COALESCE(SUM(missing), 0) FROM sources").Scan(&st.Sources, &st.Missing)
	if err != nil {
		return st, fmt.Errorf("stats: %w", err)
	}
	rows, err := c.db.QueryContext(ctx, "SELECT mime, COUNT(*) FROM originals GROUP BY mime")
	if err != nil {
		return st, fmt.Errorf("stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m string
		var n int
		if err := rows.Scan(&m, &n); err != nil {
			return st, fmt.Errorf("stats: %w", err)
		}
		st.ByMIME[m] = n
	}
	return st, rows.Err()
}

// MIMEMismatches lists sources whose extension disagrees with their content.
func (c *Catalog) MIMEMismatches(ctx context.Context) ([][3]string, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT s.uri, s.ext_mime, o.mime FROM sources s JOIN originals o ON o.sha256 = s.sha256
		WHERE s.missing = 0 AND s.ext_mime != '' AND s.ext_mime != o.mime ORDER BY s.uri`)
	if err != nil {
		return nil, fmt.Errorf("mime mismatches: %w", err)
	}
	defer rows.Close()
	var out [][3]string
	for rows.Next() {
		var r [3]string
		if err := rows.Scan(&r[0], &r[1], &r[2]); err != nil {
			return nil, fmt.Errorf("mime mismatches: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
