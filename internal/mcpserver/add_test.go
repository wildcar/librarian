package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wildcar/librarian/internal/account"
	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/intake"
	"github.com/wildcar/librarian/internal/mcpserver"
	"github.com/wildcar/librarian/internal/pipeline"
)

type fakeIntake struct {
	mu     sync.Mutex
	kicks  int
	links  []string
	labels []pipeline.Labels
	reads  int
	read   func(ctx context.Context, shas []string, sieve bool) ([]pipeline.ReadResult, error)
}

func (f *fakeIntake) Read(ctx context.Context, _ string, shas []string, sieve bool) ([]pipeline.ReadResult, error) {
	f.mu.Lock()
	f.reads++
	f.mu.Unlock()
	return f.read(ctx, shas, sieve)
}

func (f *fakeIntake) Kick() { f.mu.Lock(); f.kicks++; f.mu.Unlock() }

func (f *fakeIntake) IngestLink(accountID, link string, l pipeline.Labels) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.links = append(f.links, accountID+" "+link)
	f.labels = append(f.labels, l)
}

func TestAddDocument(t *testing.T) {
	home := t.TempDir()
	tok, _ := seed(t, home, "alpha", "Иванов Петр Сергеевич", "Протокол.", "Эхокардиография.")
	srv := mcpserver.New(home)
	defer srv.Close()
	in := &fakeIntake{}
	srv.SetIntake(in)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	s := connect(t, ts.URL+"/mcp", tok)

	pdf := "%PDF-1.4\nанализ крови\n%%EOF\n"
	out, isErr := call(t, s, "add_document", map[string]any{"reason": "сохрани мамин анализ",
		"name": `C:\Users\x\анализ.pdf`, "content": base64.StdEncoding.EncodeToString([]byte(pdf)),
		"persons": []string{"Pa"}, "attrs": []string{"вид=анализ"}, "label": "октябрь"})
	if isErr || out["batch"] == nil || out["known"] == true {
		t.Fatalf("file: %v %v", out, isErr)
	}
	// The same file again is known; a text note is stored as .txt.
	out, _ = call(t, s, "add_document", map[string]any{"reason": "ещё раз",
		"name": "a.pdf", "content": base64.URLEncoding.EncodeToString([]byte(pdf))})
	if out["known"] != true {
		t.Errorf("same file: %v", out)
	}
	if out, isErr = call(t, s, "add_document", map[string]any{"reason": "запиши", "name": "заметка", "text": "Давление 120/80"}); isErr {
		t.Errorf("text: %v", out)
	}
	if in.kicks != 2 {
		t.Errorf("kicks: %d", in.kicks)
	}

	out, isErr = call(t, s, "add_document", map[string]any{"reason": "сохрани папку", "link": "https://disk.yandex.ru/d/abc", "persons": []string{"Pa"}})
	if isErr || out["queued"] != true || len(in.links) != 1 || in.links[0] != "alpha https://disk.yandex.ru/d/abc" ||
		in.labels[0].Actor != "постоянный токен" || in.labels[0].Reason != "сохрани папку" {
		t.Errorf("link: %v %v %v", out, in.links, in.labels)
	}

	for name, args := range map[string]map[string]any{
		"no reason":      {"text": "x"},
		"two sources":    {"reason": "r", "text": "x", "link": "https://disk.yandex.ru/d/abc"},
		"nothing":        {"reason": "r"},
		"unknown person": {"reason": "r", "text": "x", "persons": []string{"ZZ"}},
		"bad attr":       {"reason": "r", "text": "x", "attrs": []string{"вид"}},
		"no name":        {"reason": "r", "content": "QUJD"},
		"not base64":     {"reason": "r", "name": "a.pdf", "content": "!!!"},
		"bad link":       {"reason": "r", "link": "https://example.com/x"},
	} {
		if out, isErr := call(t, s, "add_document", args); !isErr {
			t.Errorf("%s: accepted %v", name, out)
		}
	}

	a, err := account.Open(home, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	c, err := srv.Catalog(a)
	if err != nil {
		t.Fatal(err)
	}
	bs, err := c.Batches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var first *catalog.Batch
	for i := range bs {
		if bs[i].Label == "октябрь" {
			first = &bs[i]
		}
	}
	if len(bs) != 3 || first == nil || first.Kind != "upload" || first.Actor != "постоянный токен" ||
		first.Reason != "сохрани мамин анализ" || strings.Join(first.Persons, ",") != "Pa" || len(first.Attrs) != 1 {
		t.Errorf("batches: %+v", bs)
	}
}

// photo is a small PNG of one colour.
func photo(t *testing.T, shade uint8) string {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 40, 60))
	for i := range img.Pix {
		img.Pix[i] = shade
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestAddDocumentWaitsAndSifts(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	tok, _ := seed(t, home, "alpha", "Иванов Петр Сергеевич", "Протокол.", "Эхокардиография.")
	srv := mcpserver.New(home)
	defer srv.Close()
	a, err := account.Open(home, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	c, err := srv.Catalog(a)
	if err != nil {
		t.Fatal(err)
	}
	in := &fakeIntake{}
	srv.SetIntake(in)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	s := connect(t, ts.URL+"/mcp", tok)

	// The reader the worker would be: one page of text, one document.
	var seen []string
	in.read = func(ctx context.Context, shas []string, _ bool) ([]pipeline.ReadResult, error) {
		var out []pipeline.ReadResult
		for _, sha := range shas {
			seen = append(seen, sha)
			now := time.Now()
			for n, text := range []string{"Рецепт: амоксициллин 500 мг", "по 1 таблетке 3 раза в день"} {
				if err := c.SavePage(ctx, catalog.Page{SHA256: sha, Page: n + 1, Method: "ocr", Engine: "t", Text: text, Pipeline: 1}, now); err != nil {
					return nil, err
				}
			}
			if err := c.SaveSplit(ctx, catalog.SplitResult{SHA256: sha, Status: catalog.SplitDone, Method: "single", Engine: "-", Pipeline: 1, Starts: []int{1}, Pages: 2}, now); err != nil {
				return nil, err
			}
			out = append(out, pipeline.ReadResult{SHA256: sha, Read: true, Kept: true})
		}
		return out, nil
	}

	// Two photos of one message are the pages of one PDF; the answer holds the text.
	out, isErr := call(t, s, "add_document", map[string]any{"reason": "прислал фото рецепта", "wait_seconds": 30,
		"files": []map[string]any{{"name": "IMG_1.png", "content": photo(t, 200)}, {"name": "IMG_2.png", "content": photo(t, 90)}}})
	docs, _ := out["documents"].([]any)
	if isErr || out["status"] != "read" || len(docs) != 1 || len(seen) != 1 {
		t.Fatalf("photos: %v %v, read %d", out, isErr, len(seen))
	}
	doc := docs[0].(map[string]any)
	text, _ := doc["text"].(string)
	if doc["pages"] != float64(2) || !strings.Contains(text, "--- страница 2 ---\nпо 1 таблетке") || !strings.Contains(text, "амоксициллин") {
		t.Errorf("document: %v", doc)
	}
	if mime, err := c.OriginalMIME(ctx, seen[0]); err != nil || mime != "application/pdf" {
		t.Errorf("the photos were kept as %q: %v", mime, err)
	}
	if fs, err := c.SourceFiles(ctx, seen[0]); err != nil || len(fs) != 1 || fs[0].Name != "IMG_1.pdf" {
		t.Errorf("source: %+v %v", fs, err)
	}
	// The same photos again: known, and the text comes without a reading.
	out, _ = call(t, s, "add_document", map[string]any{"reason": "ещё раз", "wait_seconds": 30,
		"files": []map[string]any{{"name": "a.png", "content": photo(t, 200)}, {"name": "b.png", "content": photo(t, 90)}}})
	if docs, _ := out["documents"].([]any); out["status"] != "known" || len(docs) != 1 || in.reads != 1 {
		t.Errorf("known: %v, reads %d", out, in.reads)
	}

	// The sieve drops a non-document: nothing is kept, the batch goes too.
	batches := func() int {
		t.Helper()
		bs, err := c.Batches(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(bs)
	}
	before := batches()
	in.read = func(ctx context.Context, shas []string, sieve bool) ([]pipeline.ReadResult, error) {
		if !sieve {
			t.Error("the sieve flag did not reach the reader")
		}
		kept, err := c.RemoveOriginal(ctx, shas[0], time.Now())
		if err != nil {
			return nil, err
		}
		if err := intake.Discard(a.Root(), kept); err != nil {
			return nil, err
		}
		return []pipeline.ReadResult{{SHA256: shas[0], Reason: "не подшито: это не похоже на документ"}}, nil
	}
	meme := map[string]any{"reason": "вложение из чата", "sieve": true, "wait_seconds": 30,
		"name": "мем.txt", "content": base64.StdEncoding.EncodeToString([]byte("кот и понедельник"))}
	out, isErr = call(t, s, "add_document", meme)
	if nk, _ := out["not_kept"].([]any); isErr || out["status"] != "not_document" || len(nk) != 1 || out["batch"] != nil || batches() != before {
		t.Errorf("sieve: %v %v, batches %d → %d", out, isErr, before, batches())
	}
	// Sent again the same way it is not even stored; asked to save, it is.
	reads := in.reads
	out, _ = call(t, s, "add_document", meme)
	if out["status"] != "not_document" || in.reads != reads || batches() != before {
		t.Errorf("sieve again: %v, reads %d → %d", out, reads, in.reads)
	}
	delete(meme, "sieve")
	delete(meme, "wait_seconds")
	meme["reason"] = "сохрани это"
	out, isErr = call(t, s, "add_document", meme)
	if isErr || out["status"] != "queued" || out["batch"] == nil || batches() != before+1 {
		t.Errorf("asked to save: %v %v", out, isErr)
	}

	// A reading longer than the wait: the call returns, the reading goes on.
	release, finished := make(chan struct{}), make(chan struct{})
	in.read = func(context.Context, []string, bool) ([]pipeline.ReadResult, error) {
		<-release
		close(finished)
		return nil, nil
	}
	out, isErr = call(t, s, "add_document", map[string]any{"reason": "длинный скан", "wait_seconds": 1,
		"name": "скан.txt", "text": "Выписка из истории болезни на сорок страниц."})
	if isErr || out["status"] != "reading" || out["queued"] != true || out["batch"] == nil {
		t.Errorf("slow reading: %v %v", out, isErr)
	}
	close(release)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Error("the reading was cancelled with the call")
	}
}
