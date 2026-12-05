// Package embed makes the vectors behind search by meaning (ADR-0009): it
// asks a local embedding service for them and keeps an account's vectors in
// line with its texts. The service is one for the whole machine; the texts
// never leave it. When it is down nothing breaks: search goes by words.
package embed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/wildcar/librarian/internal/catalog"
)

// What a text is to the model: e5 models tell a question from what it is
// compared against.
const (
	Query   = "query"
	Passage = "passage"
)

// Embedder makes vectors.
type Embedder interface {
	// Model names the model in use; an error means the service is not ready.
	Model(ctx context.Context) (string, error)
	// Embed returns the text's normalised vector and the model that made it.
	Embed(ctx context.Context, text, kind string) (model string, vector []float32, err error)
}

// Client talks to the embedding service: POST /embed {text, kind} answers
// {model, vector}, GET /health answers {ok, model}.
type Client struct {
	URL  string // e.g. http://127.0.0.1:8091
	HTTP *http.Client
}

// New is a client of the service at url.
func New(url string) *Client {
	return &Client{URL: strings.TrimRight(url, "/"), HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// Model implements Embedder.
func (c *Client) Model(ctx context.Context) (string, error) {
	var out struct {
		OK    bool   `json:"ok"`
		Model string `json:"model"`
	}
	if err := c.call(ctx, http.MethodGet, "/health", nil, &out); err != nil {
		return "", err
	}
	if !out.OK || out.Model == "" {
		return "", fmt.Errorf("embedding service: the model is not ready")
	}
	return out.Model, nil
}

// Embed implements Embedder.
func (c *Client) Embed(ctx context.Context, text, kind string) (string, []float32, error) {
	var out struct {
		Model  string    `json:"model"`
		Vector []float32 `json:"vector"`
	}
	in := map[string]string{"text": text, "kind": kind}
	if err := c.call(ctx, http.MethodPost, "/embed", in, &out); err != nil {
		return "", nil, err
	}
	if out.Model == "" || len(out.Vector) == 0 {
		return "", nil, fmt.Errorf("embedding service: an empty answer")
	}
	return out.Model, normalise(out.Vector), nil
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("embedding service: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("embedding service: %s", res.Status)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("embedding service: %w", err)
	}
	return nil
}

// normalise scales a vector to length one, so a dot product is a cosine.
func normalise(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if n := math.Sqrt(sum); n > 0 && math.Abs(n-1) > 1e-4 {
		for i := range v {
			v[i] = float32(float64(v[i]) / n)
		}
	}
	return v
}

// PieceChars is how long one piece of a document is, in characters. The
// model reads about 500 tokens and drops the rest; 1200 Russian characters
// fit. Of them up to summaryChars are the head: the labels and the summary.
const (
	PieceChars   = 1200
	summaryChars = 400
	textChars    = PieceChars - summaryChars
)

// maxPieces bounds the vectors of one very long document.
const maxPieces = 200

// Pieces is what a document is found by: its essential text cut at paragraph
// breaks into pieces, each headed by the labels (the title and the
// characteristics) and the summary. The head says what kind of paper it is in
// general words, the piece carries the names and numbers, and a question may
// be close to either. The summary does not stand alone: a
// short general sentence is close to any short question (checked live,
// 2026-12-05), and that brings papers to questions about nothing.
func Pieces(labels, summary, essential string) []string {
	head := strings.TrimSpace(labels)
	if s := strings.TrimSpace(summary); s != "" && head != "" {
		head += "\n" + s
	} else if s != "" {
		head = s
	}
	head = clip(head, summaryChars)
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) == 0 {
			return
		}
		piece := string(cur)
		if head != "" {
			piece = head + "\n\n" + piece
		}
		out, cur = append(out, piece), nil
	}
	for _, u := range units(essential) {
		r := []rune(u)
		if len(cur) > 0 && len(cur)+2+len(r) > textChars {
			flush()
		}
		if len(cur) > 0 {
			cur = append(cur, '\n', '\n')
		}
		cur = append(cur, r...)
	}
	flush()
	if len(out) == 0 && head != "" {
		out = append(out, head) // nothing but a summary: better than not found at all
	}
	return out[:min(len(out), maxPieces)]
}

// units cuts a text into parts no longer than textChars: paragraphs, the
// lines of a paragraph that is too long, the words of a line that is.
func units(text string) []string {
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		para = strings.TrimSpace(para)
		switch {
		case para == "":
		case len([]rune(para)) <= textChars:
			out = append(out, para)
		default:
			for _, line := range strings.Split(para, "\n") {
				line = strings.TrimSpace(line)
				for len([]rune(line)) > textChars {
					head := clip(line, textChars)
					out = append(out, head)
					line = strings.TrimSpace(line[len(head):])
				}
				if line != "" {
					out = append(out, line)
				}
			}
		}
	}
	return out
}

// clip cuts a text to at most n characters, at a space when there is one in
// its second half.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := n
	for i := n; i > n/2; i-- {
		if r[i-1] == ' ' {
			cut = i
			break
		}
	}
	return string(r[:cut])
}

// source identifies the text a document's vectors were made from.
func source(pieces []string) string {
	h := sha256.Sum256([]byte(strings.Join(pieces, "\x00")))
	return hex.EncodeToString(h[:])
}

// Sync brings an account's vectors in line with its texts: a document
// without vectors, with a changed text or with vectors of another model gets
// new ones. It returns how many documents it embedded. An error means the
// service did not answer; what was done before it stays.
func Sync(ctx context.Context, c *catalog.Catalog, e Embedder) (int, error) {
	model, err := e.Model(ctx)
	if err != nil {
		return 0, err
	}
	docs, err := c.VectorSources(ctx)
	if err != nil {
		return 0, err
	}
	made := 0
	for _, d := range docs {
		pieces := Pieces(d.Labels, d.Summary, d.Essential)
		src := source(pieces)
		if len(pieces) == 0 || (d.Source == src && d.Model == model) {
			continue
		}
		vectors := make([][]float32, len(pieces))
		for i, p := range pieces {
			if _, vectors[i], err = e.Embed(ctx, p, Passage); err != nil {
				return made, err
			}
		}
		if err := c.SaveVectors(ctx, d.DocID, model, src, vectors); err != nil {
			return made, err
		}
		made++
	}
	return made, nil
}
