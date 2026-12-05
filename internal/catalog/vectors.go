package catalog

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

// Search by meaning (ADR-0009). A document's essential text, cut into pieces
// headed by its labels and its summary, is kept as vectors of a local embedding model; a
// question is compared with every piece, and a document counts by its
// closest one.
//
// The fences below were set on 2026-12-05 for multilingual-e5-small on
// made-up papers (internal/embed/live_test.go). Its similarities crowd
// together: a paper that answers the question scored 0.837–0.876, a paper
// for a question about nothing here 0.824 at most. Another model needs its
// own numbers.
const (
	// minSimilarity is how close a document must be to count as found.
	minSimilarity = 0.83
	// similarityGap drops documents this much farther than the closest one.
	similarityGap = 0.03
	// meaningLimit is how many documents meaning adds to one search.
	meaningLimit = 10
)

// VectorSource is one readable document with what its vectors were made from.
type VectorSource struct {
	DocID     string
	Labels    string // the title and the characteristics (DocLabels)
	Summary   string
	Essential string
	Source    string // of the stored vectors: a hash of their text; "" when none
	Model     string // of the stored vectors
}

// VectorSources lists the documents search can find, for the embedding step
// to see which lack vectors or have outdated ones.
func (c *Catalog) VectorSources(ctx context.Context) ([]VectorSource, error) {
	rows, err := c.db.QueryContext(ctx, labelsOf+`, d.id, COALESCE(t.summary, ''), COALESCE(t.essential, ''), COALESCE(v.source, ''), COALESCE(v.model, '')
		FROM documents d JOIN texts t ON t.doc_id = d.id
		LEFT JOIN doc_vectors v ON v.doc_id = d.id AND v.piece = 0
		WHERE t.status IN ('done', 'flagged') ORDER BY d.id`)
	if err != nil {
		return nil, fmt.Errorf("vector sources: %w", err)
	}
	defer rows.Close()
	var out []VectorSource
	for rows.Next() {
		var s VectorSource
		if err := rows.Scan(&s.Labels, &s.DocID, &s.Summary, &s.Essential, &s.Source, &s.Model); err != nil {
			return nil, fmt.Errorf("vector sources: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SaveVectors replaces a document's vectors: one per piece of its text, made
// by model from the text whose hash is source.
func (c *Catalog) SaveVectors(ctx context.Context, docID, model, source string, vectors [][]float32) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM doc_vectors WHERE doc_id = ?", docID); err != nil {
		return fmt.Errorf("vectors of %s: %w", docID, err)
	}
	for i, v := range vectors {
		_, err := tx.ExecContext(ctx, "INSERT INTO doc_vectors (doc_id, piece, model, source, vector) VALUES (?, ?, ?, ?, ?)",
			docID, i, model, source, encodeVector(v))
		if err != nil {
			return fmt.Errorf("vectors of %s: %w", docID, err)
		}
	}
	return tx.Commit()
}

func encodeVector(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}

// similarity is the cosine of a stored vector and the question's: both are
// normalised, so it is their dot product. A vector of another size is not
// comparable and scores nothing.
func similarity(stored []byte, q []float32) float64 {
	if len(stored) != 4*len(q) {
		return 0
	}
	var s float64
	for i, x := range q {
		s += float64(x) * float64(math.Float32frombits(binary.LittleEndian.Uint32(stored[4*i:])))
	}
	return s
}

// searchAsked answers a query with words. It merges up to three ranked lists
// by reciprocal rank (the scores of the searches are on different scales, so
// only the places compare):
//
//   - by words: bm25 over the labels, the summary and the essential text;
//   - by labels: the documents whose title or characteristics hold the words,
//     the newest first. A question that names a kind of paper («приём
//     гастроэнтеролога») is most often about the latest of them, and bm25
//     alone put a short old bill above the fresh records (owner, 2026-12-05);
//   - by meaning, when the query came with a vector (ADR-0009).
//
// A document high in several lists is high in the answer.
func (c *Catalog) searchAsked(ctx context.Context, q SearchQuery, match string, where []string, args []any, limit, offset int) ([]Hit, int, error) {
	cond := " WHERE " + strings.Join(where, " AND ")
	var words, labels, near []string
	var err error
	if match != "" {
		const from = "SELECT d.id FROM " + docsFrom + " JOIN docs_fts ON docs_fts.doc_id = d.id"
		if words, err = c.ids(ctx, from+cond+" AND docs_fts MATCH ? ORDER BY "+byWords, append(slices.Clone(args), match)); err != nil {
			return nil, 0, err
		}
		if labels, err = c.ids(ctx, from+cond+" AND docs_fts MATCH ? ORDER BY "+byDate, append(slices.Clone(args), "labels : ("+match+")")); err != nil {
			return nil, 0, err
		}
	}
	if len(q.Vector) > 0 {
		if near, err = c.closest(ctx, q, cond, args); err != nil {
			return nil, 0, err
		}
	}
	// On equal places: exact words go before meaning; a whole question
	// matches by words loosely, so there the words go last.
	ids := fuse(words, labels, near)
	if q.AnyWord {
		ids = fuse(labels, near, words)
	}
	total := len(ids)
	page := ids[min(offset, total):min(offset+limit, total)]
	if len(page) == 0 {
		return nil, total, nil
	}
	pageArgs := make([]any, len(page))
	place := map[string]int{}
	for i, id := range page {
		pageArgs[i], place[id] = id, i
	}
	hits, err := c.hits(ctx, " FROM "+docsFrom+" WHERE d.id IN (?"+strings.Repeat(", ?", len(page)-1)+")", pageArgs)
	if err != nil {
		return nil, 0, err
	}
	sort.Slice(hits, func(i, j int) bool { return place[hits[i].DocID] < place[hits[j].DocID] })
	return hits, total, nil
}

// ids runs a query that selects document ids.
func (c *Catalog) ids(ctx context.Context, query string, args []any) ([]string, error) {
	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("search: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	return out, nil
}

// closest lists the documents close in meaning to the question, closest
// first, among those that pass the query's filters.
func (c *Catalog) closest(ctx context.Context, q SearchQuery, cond string, args []any) ([]string, error) {
	rows, err := c.db.QueryContext(ctx, "SELECT d.id, v.vector FROM "+docsFrom+" JOIN doc_vectors v ON v.doc_id = d.id"+cond+
		" AND v.model = ?", append(slices.Clone(args), q.VectorModel)...)
	if err != nil {
		return nil, fmt.Errorf("search by meaning: %w", err)
	}
	defer rows.Close()
	best := map[string]float64{}
	for rows.Next() {
		var id string
		var v []byte
		if err := rows.Scan(&id, &v); err != nil {
			return nil, fmt.Errorf("search by meaning: %w", err)
		}
		if s := similarity(v, q.Vector); s > best[id] {
			best[id] = s
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search by meaning: %w", err)
	}
	var ids []string
	top := 0.0
	for id, s := range best {
		if s >= minSimilarity {
			ids = append(ids, id)
			top = max(top, s)
		}
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return best[id] < top-similarityGap })
	sort.Slice(ids, func(i, j int) bool {
		if best[ids[i]] != best[ids[j]] {
			return best[ids[i]] > best[ids[j]]
		}
		return ids[i] < ids[j]
	})
	return ids[:min(len(ids), meaningLimit)], nil
}

// fuse merges ranked lists by reciprocal rank. On equal scores the earlier
// list goes first.
func fuse(lists ...[]string) []string {
	const k = 60
	score := map[string]float64{}
	var ids []string
	for _, list := range lists {
		for rank, id := range list {
			if _, seen := score[id]; !seen {
				ids = append(ids, id)
			}
			score[id] += 1 / float64(k+rank+1)
		}
	}
	sort.SliceStable(ids, func(i, j int) bool { return score[ids[i]] > score[ids[j]] })
	return ids
}
