package embed

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wildcar/librarian/internal/catalog"
)

func TestPieces(t *testing.T) {
	if got := Pieces("", "", "  "); len(got) != 0 {
		t.Fatalf("an empty document has pieces: %q", got)
	}
	if got := Pieces("", "Анализ крови.", ""); len(got) != 1 || got[0] != "Анализ крови." {
		t.Fatalf("a summary alone: %q", got)
	}
	// The labels go before the summary in the head of every piece.
	if got := Pieces("Анализ гематолог", "Анализ крови.", "Гемоглобин 128."); len(got) != 1 || got[0] != "Анализ гематолог\nАнализ крови.\n\nГемоглобин 128." {
		t.Fatalf("labels, summary and text: %q", got)
	}
	para := strings.Repeat("Гемоглобин в норме. ", 20) // 400 characters
	got := Pieces("", "Анализ крови.", para+"\n\n"+para+"\n\n"+para)
	if len(got) != 2 {
		t.Fatalf("pieces: %d, want two", len(got))
	}
	// Two paragraphs fit one piece, the third starts the next: the cut is at
	// a paragraph break, and the summary heads every piece.
	if strings.Count(got[0], "\n\n") != 2 || strings.Count(got[1], "\n\n") != 1 {
		t.Errorf("the text is not cut at a paragraph break: %q | %q", got[0], got[1])
	}
	for _, p := range got {
		if !strings.HasPrefix(p, "Анализ крови.\n\n") {
			t.Errorf("a piece without the summary: %q…", p[:40])
		}
	}
	// A paragraph with no breaks at all is still cut, at spaces.
	long := Pieces("", "", strings.Repeat("слово ", 700))
	if len(long) < 3 {
		t.Fatalf("a long line gave %d pieces", len(long))
	}
	for _, p := range long {
		if n := len([]rune(p)); n > textChars {
			t.Errorf("a piece of %d characters, over %d", n, textChars)
		}
		if strings.HasPrefix(p, "лово") || strings.HasSuffix(p, "сло") {
			t.Errorf("a word is cut in two: %q…", p[:20])
		}
	}
}

func TestClient(t *testing.T) {
	ready := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ready {
			http.Error(w, "loading", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/health":
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "model": "m1"})
		case "/embed":
			var in struct{ Text, Kind string }
			json.NewDecoder(r.Body).Decode(&in)
			if in.Kind != Query || in.Text != "давление" {
				http.Error(w, "bad", http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"model": "m1", "vector": []float32{3, 4}})
		}
	}))
	defer srv.Close()
	c := New(srv.URL + "/")
	ctx := context.Background()
	if m, err := c.Model(ctx); err != nil || m != "m1" {
		t.Fatalf("model: %q, %v", m, err)
	}
	m, v, err := c.Embed(ctx, "давление", Query)
	if err != nil || m != "m1" || len(v) != 2 {
		t.Fatalf("embed: %q %v %v", m, v, err)
	}
	if math.Abs(float64(v[0])-0.6) > 1e-6 || math.Abs(float64(v[1])-0.8) > 1e-6 {
		t.Errorf("the vector is not normalised: %v", v)
	}
	ready = false
	if _, err := c.Model(ctx); err == nil {
		t.Error("a service that is loading its model counts as ready")
	}
	if _, _, err := c.Embed(ctx, "давление", Query); err == nil {
		t.Error("a refused request gave a vector")
	}
}

// fake embeds without a service and counts the calls.
type fake struct {
	model string
	calls int
	down  bool
}

func (f *fake) Model(context.Context) (string, error) {
	if f.down {
		return "", errors.New("down")
	}
	return f.model, nil
}

func (f *fake) Embed(_ context.Context, _, kind string) (string, []float32, error) {
	if f.down || kind != Passage {
		return "", nil, errors.New("down")
	}
	f.calls++
	return f.model, []float32{1, 0}, nil
}

func addDoc(t *testing.T, c *catalog.Catalog, sha, summary, essential string) string {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	if _, err := c.RecordSeen(ctx, catalog.Seen{URI: "file:///in/" + sha[:4] + ".pdf", SHA256: sha, Size: 1, MTime: now, MIME: "application/pdf", At: now}); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveSplit(ctx, catalog.SplitResult{SHA256: sha, Status: catalog.SplitDone, Method: "single", Engine: "-", Pipeline: 1, Starts: []int{1}, Pages: 1}, now); err != nil {
		t.Fatal(err)
	}
	doc := catalog.DocumentID(sha, 1)
	if err := c.SaveTexts(ctx, catalog.Texts{DocID: doc, Status: catalog.TextsDone, Summary: summary, Essential: essential, Model: "t", Pipeline: 1}, now); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestSync(t *testing.T) {
	ctx := context.Background()
	c, err := catalog.Open(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	one := addDoc(t, c, strings.Repeat("1", 64), "Рецепт.", "Лориста 50 мг.")
	addDoc(t, c, strings.Repeat("2", 64), "Счёт.", "Электроэнергия, 210 кВт·ч.")
	f := &fake{model: "m1"}

	sync := func(wantDocs, wantCalls int, why string) {
		t.Helper()
		f.calls = 0
		made, err := Sync(ctx, c, f)
		if err != nil || made != wantDocs || f.calls != wantCalls {
			t.Fatalf("%s: %d documents, %d calls, %v; want %d and %d", why, made, f.calls, err, wantDocs, wantCalls)
		}
	}
	sync(2, 2, "first run") // one piece each
	sync(0, 0, "nothing changed")

	// A changed text gets new vectors, the other document is left alone.
	if err := c.SaveTexts(ctx, catalog.Texts{DocID: one, Status: catalog.TextsDone, Summary: "Рецепт.", Essential: "Лориста 100 мг.", Model: "t", Pipeline: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	sync(1, 1, "a changed text")

	// Vectors of another model do not compare: all are made again.
	f.model = "m2"
	sync(2, 2, "a new model")

	// A service that is down is an error and changes nothing.
	f.down = true
	if _, err := Sync(ctx, c, f); err == nil {
		t.Fatal("a service that is down gave no error")
	}
	f.down = false
	sync(0, 0, "after the service came back")
}
