package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Removal is what DeleteDocument took away.
type Removal struct {
	Document Document
	// Whole says the original went too: it held no other document.
	Whole bool
	// Kept are the library's own copies of the original (file:// URIs) to
	// remove from the store when Whole; files in the owner's folders are
	// never listed.
	Kept []string
}

// Siblings counts the other documents cut from the same original.
func (c *Catalog) Siblings(ctx context.Context, d Document) (int, error) {
	var n int
	err := c.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents WHERE sha256 = ? AND id != ?", d.SHA256, d.ID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("siblings of %s: %w", d.ID, err)
	}
	return n, nil
}

// DeleteDocument removes a document for good at the owner's wish (ADR-0008):
// its texts, date, persons, characteristics and history. While the original
// holds other documents it stays, and the removed pages are remembered so a
// later split does not bring the document back. With the last document the
// original goes too: its pages, sources and batch links, and its content is
// remembered so a folder that still holds the file does not bring it back;
// sending the file again by hand does.
func (c *Catalog) DeleteDocument(ctx context.Context, docID string, at time.Time) (Removal, error) {
	var rm Removal
	ts := at.UTC().Format(time.RFC3339Nano)
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return rm, fmt.Errorf("delete %s: %w", docID, err)
	}
	defer tx.Rollback()
	d := &rm.Document
	err = tx.QueryRowContext(ctx, "SELECT id, sha256, first_page, last_page FROM documents WHERE id = ?", docID).
		Scan(&d.ID, &d.SHA256, &d.FirstPage, &d.LastPage)
	if errors.Is(err, sql.ErrNoRows) {
		return rm, fmt.Errorf("%w: %s", ErrNoDocument, docID)
	}
	if err != nil {
		return rm, fmt.Errorf("delete %s: %w", docID, err)
	}
	var others int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents WHERE sha256 = ? AND id != ?", d.SHA256, d.ID).Scan(&others); err != nil {
		return rm, fmt.Errorf("delete %s: %w", docID, err)
	}
	exec := func(q string, args ...any) error {
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return fmt.Errorf("delete %s: %w", docID, err)
		}
		return nil
	}
	// The document's own facts go with it (ON DELETE CASCADE); the search
	// index is not tied to it by a key.
	if err := exec("DELETE FROM docs_fts WHERE doc_id = ?", d.ID); err != nil {
		return rm, err
	}
	if err := exec("DELETE FROM documents WHERE id = ?", d.ID); err != nil {
		return rm, err
	}
	if others > 0 {
		err = exec(`INSERT OR REPLACE INTO removed_documents (sha256, first_page, last_page, removed) VALUES (?, ?, ?, ?)`,
			d.SHA256, d.FirstPage, d.LastPage, ts)
		if err != nil {
			return rm, err
		}
		return rm, tx.Commit()
	}
	rm.Whole = true
	if rm.Kept, err = removeOriginal(ctx, tx, d.SHA256, ts); err != nil {
		return rm, err
	}
	return rm, tx.Commit()
}

// removeOriginal forgets an original inside a transaction: its documents,
// pages, sources and batch links, and remembers its content as removed. It
// returns the library's own copies (file:// URIs) for the caller to delete.
func removeOriginal(ctx context.Context, tx *sql.Tx, sha, ts string) ([]string, error) {
	var kept []string
	rows, err := tx.QueryContext(ctx, "SELECT uri FROM sources WHERE sha256 = ? AND kept = 1", sha)
	if err != nil {
		return nil, fmt.Errorf("remove %s: %w", sha[:12], err)
	}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return nil, fmt.Errorf("remove %s: %w", sha[:12], err)
		}
		kept = append(kept, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	stmts := []string{
		"DELETE FROM docs_fts WHERE doc_id IN (SELECT id FROM documents WHERE sha256 = ?)",
		"DELETE FROM documents WHERE sha256 = ?",
	}
	for _, table := range []string{"pages", "extraction", "split", "batch_originals", "sources", "removed_documents", "originals"} {
		stmts = append(stmts, "DELETE FROM "+table+" WHERE sha256 = ?")
	}
	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q, sha); err != nil {
			return nil, fmt.Errorf("remove %s: %w", sha[:12], err)
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO removed_originals (sha256, removed) VALUES (?, ?)", sha, ts); err != nil {
		return nil, fmt.Errorf("remove %s: %w", sha[:12], err)
	}
	return kept, nil
}

// RemoveOriginal forgets a whole original that is not kept after all: the
// sieve judged it not to be a document (ADR-0009). Like DeleteDocument on
// the last document, it returns the library's own copies to delete.
func (c *Catalog) RemoveOriginal(ctx context.Context, sha string, at time.Time) ([]string, error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("remove %s: %w", sha[:12], err)
	}
	defer tx.Rollback()
	kept, err := removeOriginal(ctx, tx, sha, at.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	return kept, tx.Commit()
}

// DropEmptyBatch deletes a batch that has no originals left.
func (c *Catalog) DropEmptyBatch(ctx context.Context, id int64) error {
	_, err := c.db.ExecContext(ctx,
		"DELETE FROM batches WHERE id = ? AND NOT EXISTS (SELECT 1 FROM batch_originals WHERE batch_id = ?)", id, id)
	if err != nil {
		return fmt.Errorf("drop batch %d: %w", id, err)
	}
	return nil
}

// ExtractionOf returns the extraction status of an original ("" before the
// first attempt) and its error text.
func (c *Catalog) ExtractionOf(ctx context.Context, sha string) (status, errText string, err error) {
	var e sql.NullString
	err = c.db.QueryRowContext(ctx, "SELECT status, error FROM extraction WHERE sha256 = ?", sha).Scan(&status, &e)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("extraction of %s: %w", sha[:12], err)
	}
	return status, e.String, nil
}

// Removed says whether the owner deleted the original with this content.
func (c *Catalog) Removed(ctx context.Context, sha string) (bool, error) {
	var n int
	if err := c.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM removed_originals WHERE sha256 = ?", sha).Scan(&n); err != nil {
		return false, fmt.Errorf("removed %s: %w", sha[:12], err)
	}
	return n > 0, nil
}
