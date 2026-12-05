package mcpserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/wildcar/librarian/internal/account"
	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/embed"
	"github.com/wildcar/librarian/internal/index"
	"github.com/wildcar/librarian/internal/mcpserver"
)

// seed creates an account with one person and one document whose layers are
// ready, and returns the account token and the document id.
func seed(t *testing.T, home, id, name, summary, essential string) (string, string) {
	t.Helper()
	ctx := context.Background()
	a, err := account.Create(home, id)
	if err != nil {
		t.Fatal(err)
	}
	c, err := catalog.Open(a.CatalogPath())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	now := time.Now()
	sha := strings.Repeat(id[:1], 64)
	if _, err := c.RecordSeen(ctx, catalog.Seen{URI: "file:///Семья/" + name + "/scan.pdf", SHA256: sha, Size: 1, MTime: now, MIME: "application/pdf", At: now}); err != nil {
		t.Fatal(err)
	}
	if err := c.SavePage(ctx, catalog.Page{SHA256: sha, Page: 1, Method: "ocr", Engine: "t", Text: "Пациент: " + name + "\n" + essential, Pipeline: 1}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveSplit(ctx, catalog.SplitResult{SHA256: sha, Status: catalog.SplitDone, Method: "single", Engine: "-", Pipeline: 1, Starts: []int{1}, Pages: 1}, now); err != nil {
		t.Fatal(err)
	}
	doc := catalog.DocumentID(sha, 1)
	if err := c.SaveTexts(ctx, catalog.Texts{DocID: doc, Status: catalog.TextsDone, Summary: summary, Essential: "Пациент: " + name + "\n" + essential, Model: "t", Pipeline: 1}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.AddPerson(ctx, catalog.Person{Code: "P" + id[:1], Label: "Папа", FullName: name}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := index.Run(ctx, c, now); err != nil {
		t.Fatal(err)
	}
	tok, err := a.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	return tok, doc
}

type bearer struct {
	token string
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, url, token string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	s, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: url, HTTPClient: &http.Client{Transport: bearer{token}}, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func call(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var out map[string]any
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &out)
	return out, res.IsError
}

func TestServerIsolationAndTools(t *testing.T) {
	home := t.TempDir()
	tokA, docA := seed(t, home, "alpha", "Иванов Петр Сергеевич",
		"Протокол эхокардиографии от 02.04.2022: пациент, кардиолог, норма.", "Эхокардиография: норма. Иванов.")
	tokB, docB := seed(t, home, "beta", "Петров Илья Олегович",
		"Протокол эхокардиографии от 05.05.2023: пациент, кардиолог, стеноз.", "Эхокардиография: стеноз.")

	srv := mcpserver.New(home)
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	url := ts.URL + "/mcp"

	// No token, a wrong token: refused before any MCP traffic.
	for name, tok := range map[string]string{"none": "", "wrong": "lib_alpha_nope"} {
		req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{}`))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s token: status %d", name, resp.StatusCode)
		}
	}

	a := connect(t, url, tokA)
	persons, _ := call(t, a, "list_persons", nil)
	pb, _ := json.Marshal(persons)
	if !strings.Contains(string(pb), `"Папа"`) || strings.Contains(string(pb), "Иванов") || strings.Contains(string(pb), "Петров") {
		t.Errorf("list_persons: %s", pb)
	}

	// Both accounts hold an echo protocol; alpha sees only its own.
	found, _ := call(t, a, "search_documents", map[string]any{"query": "эхокардиографию"})
	fb, _ := json.Marshal(found)
	if !strings.Contains(string(fb), docA) || strings.Contains(string(fb), docB) {
		t.Errorf("alpha search: %s", fb)
	}
	if strings.Contains(string(fb), "Семья") || strings.Contains(string(fb), "scan.pdf") {
		t.Errorf("search leaks source paths: %s", fb)
	}
	// The essential text comes with the results only when asked for.
	if strings.Contains(string(fb), "Иванов") || strings.Contains(string(fb), `"essential"`) {
		t.Errorf("search gives the essential text unasked: %s", fb)
	}
	full, _ := call(t, a, "search_documents", map[string]any{"query": "эхокардиографию", "essential": true})
	if fb, _ := json.Marshal(full); !strings.Contains(string(fb), "Пациент: Иванов") || strings.Contains(string(fb), docB) {
		t.Errorf("search with the essential text: %s", fb)
	}
	// A whole question finds nothing when every word must occur, and the
	// document when one word is enough; a question of common words finds nothing.
	const question = "когда мне делали эхокардиографию и что сказал врач?"
	if strict, _ := call(t, a, "search_documents", map[string]any{"query": question}); strict["total"] != float64(0) {
		t.Errorf("all words: %v", strict)
	}
	if loose, _ := call(t, a, "search_documents", map[string]any{"query": question, "any_word": true}); loose["total"] != float64(1) {
		t.Errorf("any word: %v", loose)
	}
	if none, _ := call(t, a, "search_documents", map[string]any{"query": "а что это было?", "any_word": true}); none["total"] != float64(0) {
		t.Errorf("common words: %v", none)
	}
	byPerson, _ := call(t, a, "search_documents", map[string]any{"person": "Pa", "date_from": "2022-01-01", "date_to": "2022-12-31"})
	if docs, _ := byPerson["documents"].([]any); len(docs) != 1 {
		t.Errorf("person and date filter: %v", byPerson)
	}
	if _, isErr := call(t, a, "search_documents", map[string]any{"date_from": "02.04.2022"}); !isErr {
		t.Error("bad date format accepted")
	}

	// Summary by default; essential on request; another account's id is not found.
	doc, _ := call(t, a, "get_document", map[string]any{"id": docA})
	if doc["layer"] != "summary" || strings.Contains(doc["text"].(string), "Иванов") || doc["date"] != "2022-04-02" {
		t.Errorf("get_document default: %v", doc)
	}
	ess, _ := call(t, a, "get_document", map[string]any{"id": docA, "layer": "essential"})
	if !strings.Contains(ess["text"].(string), "Иванов") {
		t.Errorf("essential on request: %v", ess)
	}
	if _, isErr := call(t, a, "get_document", map[string]any{"id": docB}); !isErr {
		t.Error("alpha read beta's document")
	}

	b := connect(t, url, tokB)
	other, _ := call(t, b, "search_documents", map[string]any{"query": "стеноз"})
	ob, _ := json.Marshal(other)
	if !strings.Contains(string(ob), docB) || strings.Contains(string(ob), docA) {
		t.Errorf("beta search: %s", ob)
	}
}

// addDoc adds a one-page document to an account's catalog; summary decides
// the date, essential decides the person link (index.Run).
func addDoc(t *testing.T, c *catalog.Catalog, sha, summary, essential string, tx catalog.Texts) string {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	if _, err := c.RecordSeen(ctx, catalog.Seen{URI: "file:///in/" + sha[:4] + ".pdf", SHA256: sha, Size: 1, MTime: now, MIME: "application/pdf", At: now}); err != nil {
		t.Fatal(err)
	}
	if err := c.SavePage(ctx, catalog.Page{SHA256: sha, Page: 1, Method: "ocr", Engine: "t", Text: essential, Pipeline: 1}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveSplit(ctx, catalog.SplitResult{SHA256: sha, Status: catalog.SplitDone, Method: "single", Engine: "-", Pipeline: 1, Starts: []int{1}, Pages: 1}, now); err != nil {
		t.Fatal(err)
	}
	doc := catalog.DocumentID(sha, 1)
	tx.DocID, tx.Summary, tx.Essential, tx.Model, tx.Pipeline = doc, summary, essential, "t", 1
	if tx.Status == "" {
		tx.Status = catalog.TextsDone
	}
	if err := c.SaveTexts(ctx, tx, now); err != nil {
		t.Fatal(err)
	}
	return doc
}

func ids(t *testing.T, out map[string]any) []string {
	t.Helper()
	var r []string
	docs, _ := out["documents"].([]any)
	for _, d := range docs {
		r = append(r, d.(map[string]any)["id"].(string))
	}
	return r
}

func TestSearchPagingMissingAndReview(t *testing.T) {
	home := t.TempDir()
	tok, dated := seed(t, home, "gamma", "Иванов Петр Сергеевич",
		"Протокол эхокардиографии от 02.04.2022: пациент, кардиолог, норма.", "Эхокардиография: норма.")
	a, err := account.Open(home, "gamma")
	if err != nil {
		t.Fatal(err)
	}
	c, err := catalog.Open(a.CatalogPath())
	if err != nil {
		t.Fatal(err)
	}
	newer := addDoc(t, c, strings.Repeat("2", 64), "Направление от 12.09.2023 на МРТ.", "Пациент: Иванов Петр Сергеевич\nМРТ.", catalog.Texts{})
	bare := addDoc(t, c, strings.Repeat("3", 64), "Фотография инструкции к чайнику.", "Чайник. Сидоров.",
		catalog.Texts{Status: catalog.TextsFlagged, Flags: "утечка «Сидоров»; нет в тексте «28»"})
	if _, err := index.Run(context.Background(), c, time.Now()); err != nil {
		t.Fatal(err)
	}
	c.Close()

	srv := mcpserver.New(home)
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	s := connect(t, ts.URL+"/mcp", tok)

	// Paging walks every document exactly once: newest first, undated last.
	p1, _ := call(t, s, "search_documents", map[string]any{"limit": 2})
	if p1["total"] != float64(3) || p1["next_offset"] != float64(2) || strings.Join(ids(t, p1), ",") != newer+","+dated {
		t.Errorf("page 1: %v", p1)
	}
	p2, _ := call(t, s, "search_documents", map[string]any{"limit": 2, "offset": 2})
	if _, more := p2["next_offset"]; more || strings.Join(ids(t, p2), ",") != bare {
		t.Errorf("page 2: %v", p2)
	}

	// An absent characteristic is searchable on its own and next to a filter.
	for name, tc := range map[string]struct {
		args map[string]any
		want []string
	}{
		"no date":           {map[string]any{"missing": []string{"date"}}, []string{bare}},
		"period or no date": {map[string]any{"date_from": "2023-01-01", "missing": []string{"date"}}, []string{newer, bare}},
		"no person":         {map[string]any{"missing": []string{"person"}}, []string{bare}},
		"person or nobody":  {map[string]any{"person": "Pg", "missing": []string{"person"}}, []string{newer, dated, bare}},
		"person only":       {map[string]any{"person": "Pg"}, []string{newer, dated}},
	} {
		out, isErr := call(t, s, "search_documents", tc.args)
		if got := ids(t, out); isErr || strings.Join(got, ",") != strings.Join(tc.want, ",") || out["total"] != float64(len(tc.want)) {
			t.Errorf("%s: %v", name, out)
		}
	}
	// Any other name is a characteristic key; no document has this one.
	if out, isErr := call(t, s, "search_documents", map[string]any{"missing": []string{"цвет"}}); isErr || out["total"] != float64(3) {
		t.Errorf("missing characteristic: %v", out)
	}
	if _, isErr := call(t, s, "search_documents", map[string]any{"attrs": []string{"цвет"}}); !isErr {
		t.Error("characteristic without a value accepted")
	}

	// Review names the kind of problem and never the leaked word itself.
	got, _ := call(t, s, "get_document", map[string]any{"id": bare})
	gb, _ := json.Marshal(got["review"])
	for _, want := range []string{"возможны персональные данные", "которых нет в документе"} {
		if !strings.Contains(string(gb), want) {
			t.Errorf("review lacks %q: %s", want, gb)
		}
	}
	if strings.Contains(string(gb), "Сидоров") {
		t.Errorf("review leaks the caught name: %s", gb)
	}
	clean, _ := call(t, s, "get_document", map[string]any{"id": dated})
	if r, ok := clean["review"].([]any); !ok || len(r) != 0 {
		t.Errorf("clean document review: %v", clean["review"])
	}
}

// meaningFake stands in for the embedding service: a text about blood
// pressure or its medicine points one way, a text about electricity another,
// everything else nowhere near either.
type meaningFake struct {
	down bool
}

func (f *meaningFake) Model(context.Context) (string, error) { return "fake", nil }

func (f *meaningFake) Embed(_ context.Context, text, kind string) (string, []float32, error) {
	if f.down {
		return "", nil, errors.New("down")
	}
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "лориста"), strings.Contains(low, "давлени"):
		return "fake", []float32{1, 0, 0, 0}, nil
	case strings.Contains(low, "электроэнерг"), strings.Contains(low, "за свет"):
		return "fake", []float32{0, 1, 0, 0}, nil
	case kind == embed.Query:
		return "fake", []float32{0, 0, 1, 0}, nil
	}
	return "fake", []float32{0, 0, 0, 1}, nil
}

func TestSearchByMeaning(t *testing.T) {
	home := t.TempDir()
	tok, recipe := seed(t, home, "delta", "Иванов Петр Сергеевич", "Рецепт от терапевта.", "Лориста 50 мг, по одной утром.")
	a, err := account.Open(home, "delta")
	if err != nil {
		t.Fatal(err)
	}
	c, err := catalog.Open(a.CatalogPath())
	if err != nil {
		t.Fatal(err)
	}
	bill := addDoc(t, c, strings.Repeat("2", 64), "Счёт за октябрь.", "Электроэнергия: 210 кВт·ч, к оплате 1386 руб.", catalog.Texts{})
	echo := addDoc(t, c, strings.Repeat("3", 64), "Протокол эхокардиографии.", "Эхокардиография: фракция выброса 58 %.", catalog.Texts{})
	if _, err := index.Run(context.Background(), c, time.Now()); err != nil {
		t.Fatal(err)
	}
	fake := &meaningFake{}
	if made, err := embed.Sync(context.Background(), c, fake); err != nil || made != 3 {
		t.Fatalf("vectors: %d documents, %v", made, err)
	}
	c.Close()

	srv := mcpserver.New(home)
	defer srv.Close()
	srv.SetEmbedder(fake)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	s := connect(t, ts.URL+"/mcp", tok)
	defer s.Close()
	search := func(args map[string]any) []string {
		t.Helper()
		out, isErr := call(t, s, "search_documents", args)
		if isErr {
			t.Fatalf("search %v failed: %v", args, out)
		}
		if got := ids(t, out); int(out["total"].(float64)) != len(got) {
			t.Fatalf("search %v: total %v, documents %v", args, out["total"], got)
		}
		return ids(t, out)
	}

	// No word of the question is in the recipe: it is found by meaning alone.
	if got := search(map[string]any{"query": "таблетки от давления", "any_word": true}); !slices.Equal(got, []string{recipe}) {
		t.Errorf("by meaning: %v, want the recipe %s", got, recipe)
	}
	// Words and meaning together. In a whole question meaning goes first,
	// with exact words the words do.
	if got := search(map[string]any{"query": "эхокардиография и что от давления", "any_word": true}); !slices.Equal(got, []string{recipe, echo}) {
		t.Errorf("a question: %v, want %v", got, []string{recipe, echo})
	}
	if got := search(map[string]any{"query": "счёт"}); !slices.Equal(got, []string{bill}) {
		t.Errorf("exact words: %v, want the bill %s", got, bill)
	}
	if got := search(map[string]any{"query": "эхокардиография давление"}); !slices.Equal(got, []string{recipe}) {
		// Both words are in no document, so words find nothing; meaning does.
		t.Errorf("words that match nothing: %v, want the recipe by meaning", got)
	}
	// Filters hold for what meaning finds too.
	if got := search(map[string]any{"query": "сколько платить за свет", "any_word": true, "missing": []string{"person"}}); !slices.Equal(got, []string{bill}) {
		t.Errorf("with a filter: %v, want the bill %s", got, bill)
	}
	if got := search(map[string]any{"query": "таблетки от давления", "any_word": true, "missing": []string{"person"}}); len(got) != 0 {
		t.Errorf("the recipe has a person and must not pass the filter: %v", got)
	}
	// A question close to nothing finds nothing.
	if got := search(map[string]any{"query": "какая завтра погода", "any_word": true}); len(got) != 0 {
		t.Errorf("an unrelated question: %v", got)
	}
	// Without a query nothing is embedded: the plain listing stays whole.
	if got := search(map[string]any{}); len(got) != 3 {
		t.Errorf("listing: %v", got)
	}
	// The service is down: the search goes by words and does not fail.
	fake.down = true
	if got := search(map[string]any{"query": "таблетки от давления", "any_word": true}); len(got) != 0 {
		t.Errorf("without the service: %v, want nothing by words", got)
	}
	if got := search(map[string]any{"query": "эхокардиография", "any_word": true}); !slices.Equal(got, []string{echo}) {
		t.Errorf("without the service, by words: %v, want %s", got, echo)
	}
}

// A question that names a kind of paper finds the papers of that kind by
// their characteristic, the newest first, even when the word is in no text
// (owner, 2026-12-05: «последний приём гастроэнтеролога» answered from 2022).
func TestSearchByLabelsNewestFirst(t *testing.T) {
	home := t.TempDir()
	tok, _ := seed(t, home, "omega", "Иванов Петр Сергеевич", "Протокол эхокардиографии.", "Эхокардиография: норма.")
	a, err := account.Open(home, "omega")
	if err != nil {
		t.Fatal(err)
	}
	c, err := catalog.Open(a.CatalogPath())
	if err != nil {
		t.Fatal(err)
	}
	bill := addDoc(t, c, strings.Repeat("2", 64), "Детализация медицинских услуг от 03.04.2022.", "Первичный приём гастроэнтеролога. Гастропанель.", catalog.Texts{})
	autumn := addDoc(t, c, strings.Repeat("3", 64), "Рекомендации по лечению.", "Омепразол 20 мг утром, диета.", catalog.Texts{})
	latest := addDoc(t, c, strings.Repeat("4", 64), "Рекомендации по лечению.", "Ребамипид три раза в день, контроль через месяц.", catalog.Texts{})
	if _, err := index.Run(context.Background(), c, time.Now()); err != nil {
		t.Fatal(err)
	}
	c.Close()

	srv := mcpserver.New(home)
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	s := connect(t, ts.URL+"/mcp", tok)
	defer s.Close()
	for id, date := range map[string]string{autumn: "2026-09-02", latest: "2026-10-04"} {
		if out, isErr := call(t, s, "update_document", map[string]any{"id": id, "reason": "тест",
			"add_attrs": []string{"специальность=гастроэнтеролог"}, "date": date}); isErr {
			t.Fatalf("update %s: %v", id, out)
		}
	}
	out, isErr := call(t, s, "search_documents", map[string]any{"query": "Когда у меня был последний прием гастроэнтеролога?", "any_word": true})
	if isErr {
		t.Fatalf("search: %v", out)
	}
	if got, want := ids(t, out), []string{latest, autumn, bill}; !slices.Equal(got, want) {
		t.Errorf("found %v, want the newest record first: %v", got, want)
	}
	// By id: the documents an earlier answer rested on, whatever the words.
	out, _ = call(t, s, "search_documents", map[string]any{"ids": []string{bill, autumn, "no-such-1"}, "essential": true})
	byID := ids(t, out)
	slices.Sort(byID)
	if want := []string{bill, autumn}; !slices.Equal(byID, want) {
		t.Errorf("by id: %v, want %v", byID, want)
	}
	// Exact words find by the characteristic too.
	out, _ = call(t, s, "search_documents", map[string]any{"query": "гастроэнтеролог рекомендации"})
	got := ids(t, out)
	slices.Sort(got)
	if want := []string{autumn, latest}; !slices.Equal(got, want) {
		t.Errorf("exact words: %v, want %v", got, want)
	}
}

func TestUpdateDocumentByAssistant(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	tok, doc := seed(t, home, "delta", "Иванов Петр Сергеевич",
		"Направление от 12.09.2026 на приём 08.10.2026.", "Направление. Иванов.")
	srv := mcpserver.New(home)
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	s := connect(t, ts.URL+"/mcp", tok)

	if _, isErr := call(t, s, "update_document", map[string]any{"id": doc, "date": "2026-09-12"}); !isErr {
		t.Error("a change without the user's words accepted")
	}
	out, isErr := call(t, s, "update_document", map[string]any{"id": doc, "reason": "пользователь: это не папин, дата 12 сентября",
		"remove_persons": []string{"Pd"}, "add_attrs": []string{"тема=МРТ"}, "date": "2026-09-12"})
	if isErr {
		t.Fatalf("update: %v", out)
	}
	ob, _ := json.Marshal(out)
	if p, _ := out["persons"].([]any); len(p) != 0 || out["date"] != "2026-09-12" ||
		!strings.Contains(string(ob), "МРТ") || !strings.Contains(string(ob), "правка ассистента") ||
		!strings.Contains(out["date_source"].(string), "ассистентом") {
		t.Errorf("after update: %s", ob)
	}

	// The owner's own date stands: the assistant may not change it.
	a, err := account.Open(home, "delta")
	if err != nil {
		t.Fatal(err)
	}
	c, err := catalog.Open(a.CatalogPath())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	owners := "2026-09-11"
	if err := c.ChangeDocument(ctx, doc, catalog.DocChange{Date: &owners}, catalog.OriginOwner, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, isErr := call(t, s, "update_document", map[string]any{"id": doc, "reason": "x", "date": "2026-09-12"}); !isErr {
		t.Error("the assistant overwrote the owner's date")
	}
	log, _ := c.DocChanges(ctx, doc)
	if len(log) != 2 || log[0].Origin != catalog.OriginAssistant || !strings.Contains(log[0].Reason, "не папин") {
		t.Errorf("log: %+v", log)
	}

	// Revert: the person comes back from the name in the text; the characteristic goes.
	if n, err := c.RevertAssistant(ctx, doc); err != nil || n != 2 { // the unlink and the characteristic
		t.Errorf("revert: %d %v", n, err)
	}
	if err := index.Doc(ctx, c, doc, time.Now()); err != nil {
		t.Fatal(err)
	}
	if p, _ := c.DocPersons(ctx, doc); strings.Join(p, ",") != "Pd" {
		t.Errorf("after revert persons %v", p)
	}
	if r, _ := c.DocReview(ctx, doc); len(r) != 0 {
		t.Errorf("after revert review %v", r)
	}

	// Confirm: an assistant's change becomes the owner's and leaves review.
	if _, isErr := call(t, s, "update_document", map[string]any{"id": doc, "reason": "пользователь: тег поездка", "add_attrs": []string{"тег=поездка"}}); isErr {
		t.Fatal("second update")
	}
	if n, err := c.ConfirmAssistant(ctx, doc); err != nil || n != 1 {
		t.Errorf("confirm: %d %v", n, err)
	}
	if r, _ := c.DocReview(ctx, doc); len(r) != 0 {
		t.Errorf("after confirm review %v", r)
	}
}
