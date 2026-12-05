package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wildcar/librarian/internal/account"
	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/intake"
	"github.com/wildcar/librarian/internal/pipeline"
	"github.com/wildcar/librarian/internal/router"
)

// judge is a model that calls a text with the word «мем» not a document.
type judge struct{ calls int }

func (j *judge) Chat(_ context.Context, r router.ChatRequest) (router.ChatReply, error) {
	j.calls++
	if _, text, _ := strings.Cut(r.Text, "Текст:"); strings.Contains(text, "мем") {
		return router.ChatReply{Text: `{"document": false}`}, nil
	}
	return router.ChatReply{Text: `{"document": true}`}, nil
}

func TestReadWithSieve(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	a, err := account.Create(home, "acc")
	if err != nil {
		t.Fatal(err)
	}
	c, err := catalog.Open(a.CatalogPath())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	store := func(name, text string) intake.Stored {
		t.Helper()
		st, err := intake.Store(ctx, c, a.Root(), name, strings.NewReader(text), 1<<20)
		if err != nil || !st.New {
			t.Fatalf("store %s: %+v %v", name, st, err)
		}
		return st
	}
	file := func(st intake.Stored) string {
		return filepath.Join(a.Root(), "files", st.SHA256[:2], st.SHA256+".txt")
	}
	paper := store("справка.txt", "Справка выдана Иванову Петру Сергеевичу в том, что он прошёл осмотр 12.03.2025.")
	short := store("подпись.txt", "Привет!")
	meme := store("картинка.txt", "Это мем про кота, который не хочет вставать в понедельник утром, и подпись под ним.")

	model := &judge{}
	w := &pipeline.Worker{Home: home,
		Catalog: func(*account.Account) (*catalog.Catalog, error) { return c, nil },
		Tools: pipeline.Tools{Model: func(context.Context) (router.Chatter, func(), error) {
			return model, func() {}, nil
		}}}
	res, err := w.Read(ctx, "acc", []string{paper.SHA256, short.SHA256, meme.SHA256}, true)
	if err != nil || len(res) != 3 {
		t.Fatalf("read: %+v %v", res, err)
	}
	if !res[0].Read || !res[0].Kept || res[1].Kept || res[2].Kept || res[1].Reason == "" || res[2].Reason == "" {
		t.Errorf("results: %+v", res)
	}
	if model.calls != 2 { // the short one is dropped without a model
		t.Errorf("model calls: %d", model.calls)
	}
	if docs, _ := c.Documents(ctx, paper.SHA256); len(docs) != 1 {
		t.Errorf("the paper has %d documents", len(docs))
	}
	for _, st := range []intake.Stored{short, meme} {
		if docs, _ := c.Documents(ctx, st.SHA256); len(docs) != 0 {
			t.Errorf("%s: documents left: %d", st.Name, len(docs))
		}
		if gone, _ := c.Removed(ctx, st.SHA256); !gone {
			t.Errorf("%s: not remembered as removed", st.Name)
		}
		if _, err := os.Stat(file(st)); !os.IsNotExist(err) {
			t.Errorf("%s: the file is still in the store: %v", st.Name, err)
		}
	}
	if _, err := os.Stat(file(paper)); err != nil {
		t.Errorf("the paper's file: %v", err)
	}

	// Without the sieve everything sent is kept, however short.
	note := store("заметка.txt", "Давление 120/80")
	res, err = w.Read(ctx, "acc", []string{note.SHA256}, false)
	if err != nil || len(res) != 1 || !res[0].Read || !res[0].Kept || model.calls != 2 {
		t.Errorf("no sieve: %+v %v, %d model calls", res, err, model.calls)
	}
}
