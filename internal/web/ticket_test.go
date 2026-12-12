package web_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wildcar/librarian/internal/account"
	"github.com/wildcar/librarian/internal/users"
)

// clock is a time the test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// key issues the account's key, as `librarian token create` does.
func key(t *testing.T, home, id string) string {
	t.Helper()
	a, err := account.Open(home, id)
	if err != nil {
		t.Fatal(err)
	}
	k, err := a.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// askTicket is the other server's request: a Bearer token and a JSON body,
// no cookie. It returns the status and the address from the answer.
func askTicket(t *testing.T, base, bearer, body string, header ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", base+"/login/ticket", strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out struct {
		URL       string `json:"url"`
		ExpiresIn int    `json:"expires_in"`
	}
	json.Unmarshal(raw, &out)
	if resp.StatusCode == 200 {
		if out.ExpiresIn != 60 {
			t.Errorf("expires_in: %s", raw)
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("the answer with a ticket may be cached: %v", resp.Header)
		}
	}
	return resp.StatusCode, out.URL
}

// enter opens a ticket's address in the browser and returns where it leads.
func (b *browser) enter(address string) (int, string, http.Header) {
	b.t.Helper()
	resp, err := b.c.Get(address)
	if err != nil {
		b.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location"), resp.Header
}

// TestTicketEntry is the contract with «ИИшечка» (ADR-0007, "Entry by the
// account's key"): the account's key is traded for an address that works once
// within a minute and opens that account's session on the page asked for.
func TestTicketEntry(t *testing.T) {
	home := t.TempDir()
	ours := makeAccount(t, home, "acc", "Пациент: Евтушенко Борис Васильевич. ЭКГ")
	theirs := makeAccount(t, home, "other", "Чужой документ")
	clk := &clock{t: time.Now()}
	ts, reg, _ := serviceAt(t, home, &outbox{}, nil, clk.now)
	ctx := context.Background()
	// No e-mail is bound to "acc": the ticket needs none.
	ourKey, theirKey := key(t, home, "acc"), key(t, home, "other")

	// A good ticket: the address is on the public site, the browser lands on
	// the document and is in.
	code, address := askTicket(t, ts.URL, ourKey, `{"next": "/doc/`+ours+`"}`)
	if code != 200 || !strings.HasPrefix(address, ts.URL+"/login/enter?t=") {
		t.Fatalf("ticket: %d %q", code, address)
	}
	if secret := strings.TrimPrefix(address, ts.URL+"/login/enter?t="); len(secret) < 22 {
		t.Errorf("ticket %q is shorter than 128 bits", secret)
	}
	b := newBrowser(t, ts.URL)
	status, loc, h := b.enter(address)
	if status != 303 || loc != "/doc/"+ours {
		t.Fatalf("enter: %d %q", status, loc)
	}
	if h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("enter headers: %v", h)
	}
	if code, _, page := b.do("GET", loc, nil); code != 200 || !strings.Contains(page, "Заключение кардиолога") || !strings.Contains(page, "аккаунт acc") {
		t.Errorf("the document after the ticket: %d %s", code, page)
	}
	if code, _, _ := b.do("GET", "/doc/"+theirs, nil); code != 404 {
		t.Errorf("another account's document: %d", code)
	}

	// The same ticket again, in another browser: the front page, then the
	// usual login.
	again := newBrowser(t, ts.URL)
	if status, loc, h := again.enter(address); status != 303 || loc != "/" || h.Get("Set-Cookie") != "" ||
		h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("a used ticket: %d %q %v", status, loc, h)
	}
	if code, loc, _ := again.do("GET", "/", nil); code != 303 || loc != "/login" {
		t.Errorf("after a used ticket: %d %q", code, loc)
	}
	// ...and in the browser that is in already it changes nothing.
	if status, loc, _ := b.enter(address); status != 303 || loc != "/" {
		t.Errorf("a used ticket, signed in: %d %q", status, loc)
	}
	if code, _, _ := b.do("GET", "/", nil); code != 200 {
		t.Errorf("the session after a used ticket: %d", code)
	}

	// A ticket older than a minute.
	_, address = askTicket(t, ts.URL, ourKey, `{"next": "/inbox"}`)
	clk.add(61 * time.Second)
	late := newBrowser(t, ts.URL)
	if status, loc, _ := late.enter(address); status != 303 || loc != "/" {
		t.Errorf("an expired ticket: %d %q", status, loc)
	}
	if code, loc, _ := late.do("GET", "/inbox", nil); code != 303 || loc != "/login" {
		t.Errorf("after an expired ticket: %d %q", code, loc)
	}
	// One second before that it works.
	_, address = askTicket(t, ts.URL, ourKey, `{"next": "/inbox"}`)
	clk.add(59 * time.Second)
	if status, loc, _ := late.enter(address); status != 303 || loc != "/inbox" {
		t.Errorf("a ticket of 59 seconds: %d %q", status, loc)
	}
	for _, forged := range []string{"", "forged", strings.Repeat("A", 43)} {
		if status, loc, _ := newBrowser(t, ts.URL).enter(ts.URL + "/login/enter?t=" + forged); status != 303 || loc != "/" {
			t.Errorf("forged ticket %q: %d %q", forged, status, loc)
		}
	}

	// No body and an empty one mean the front page.
	for _, body := range []string{"", "{}", `{"next": ""}`} {
		code, address := askTicket(t, ts.URL, ourKey, body)
		if code != 200 {
			t.Fatalf("body %q: %d", body, code)
		}
		if _, loc, _ := newBrowser(t, ts.URL).enter(address); loc != "/" {
			t.Errorf("body %q leads to %q", body, loc)
		}
	}
	// A path with a query is a local path too.
	_, address = askTicket(t, ts.URL, ourKey, `{"next": "/?by=year"}`)
	if _, loc, _ := newBrowser(t, ts.URL).enter(address); loc != "/?by=year" {
		t.Errorf("next with a query leads to %q", loc)
	}

	// Somebody else's key opens somebody else's account, never ours; a key
	// that is not one opens nothing.
	_, address = askTicket(t, ts.URL, theirKey, `{"next": "/doc/`+ours+`"}`)
	stranger := newBrowser(t, ts.URL)
	stranger.enter(address)
	if code, _, _ := stranger.do("GET", "/doc/"+ours, nil); code != 404 {
		t.Errorf("our document by their key: %d", code)
	}
	if code, _, page := stranger.do("GET", "/doc/"+theirs, nil); code != 200 || !strings.Contains(page, "аккаунт other") {
		t.Errorf("their document by their key: %d", code)
	}
	for _, bad := range []string{"", "lib_acc_" + strings.Repeat("A", 43), "lib_nobody_" + strings.Repeat("A", 43),
		strings.Replace(theirKey, "lib_other_", "lib_acc_", 1), "garbage"} {
		if code, address := askTicket(t, ts.URL, bad, `{}`); code != 401 || address != "" {
			t.Errorf("key %q: %d %q", bad, code, address)
		}
	}
	// The key in another scheme is not a key.
	req, _ := http.NewRequest("POST", ts.URL+"/login/ticket", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Basic "+ourKey)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 401 {
		t.Errorf("Basic: %v %v", resp, err)
	}

	// An assistant's OAuth token opens /mcp and must not become a session.
	if err := reg.SetEmail(ctx, "owner@example.org", "acc", clk.now()); err != nil {
		t.Fatal(err)
	}
	c, err := reg.RegisterClient(ctx, "Claude", []string{"https://claude.ai/api/mcp/auth_callback"}, false, clk.now())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("verifier"))
	ask := users.AuthRequest{ClientID: c.ID, RedirectURI: c.RedirectURIs[0], Challenge: base64.RawURLEncoding.EncodeToString(sum[:])}
	oauthCode, err := reg.IssueCode(ctx, "owner@example.org", ask, clk.now())
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := reg.Exchange(ctx, oauthCode, c.ID, "", ask.RedirectURI, "verifier", clk.now())
	if err != nil {
		t.Fatal(err)
	}
	if a, err := reg.VerifyAccess(ctx, tokens.Access, clk.now()); err != nil || a.Account != "acc" {
		t.Fatalf("the assistant's token is not live: %+v %v", a, err)
	}
	for _, tok := range []string{tokens.Access, tokens.Refresh} {
		if code, address := askTicket(t, ts.URL, tok, `{}`); code != 401 || address != "" {
			t.Errorf("an assistant's token got a ticket: %d %q", code, address)
		}
	}

	// next must be a path on this site.
	for _, next := range []string{"https://evil.example/", "http://evil.example/doc/1", "//evil.example", "//evil.example/doc/1",
		`/\\evil.example`, `\\/evil.example`, "/\\t/evil.example", "/doc\\n/1", "doc/1", "evil.example", "javascript:alert(1)",
		ts.URL + "/doc/1", "/" + strings.Repeat("a", 2000)} {
		if code, address := askTicket(t, ts.URL, ourKey, `{"next": "`+next+`"}`); code != 400 || address != "" {
			t.Errorf("next %q: %d %q", next, code, address)
		}
	}
	for _, body := range []string{`{"next": 5}`, `not json`, `["/"]`} {
		if code, _ := askTicket(t, ts.URL, ourKey, body); code != 400 {
			t.Errorf("body %q: %d", body, code)
		}
	}
	// A bad key is told before a bad body.
	if code, _ := askTicket(t, ts.URL, "garbage", `not json`); code != 401 {
		t.Errorf("bad key and bad body: %d", code)
	}

	// Another server's request carries no Origin; one that does is not cut
	// either, the key is what counts.
	if code, _ := askTicket(t, ts.URL, ourKey, `{}`, "Origin", "https://iishu.ru"); code != 200 {
		t.Errorf("with an Origin: %d", code)
	}
	// Only POST asks for a ticket, only GET spends one.
	if resp, err := http.Get(ts.URL + "/login/ticket"); err != nil || resp.StatusCode != 405 {
		t.Errorf("GET /login/ticket: %v %v", resp, err)
	}
	_, address = askTicket(t, ts.URL, ourKey, `{}`)
	if resp, err := http.Post(address, "text/plain", nil); err != nil || resp.StatusCode != 405 {
		t.Errorf("POST /login/enter: %v %v", resp, err)
	}
	if status, loc, _ := newBrowser(t, ts.URL).enter(address); status != 303 || loc != "/" {
		t.Errorf("the ticket after a refused POST: %d %q", status, loc)
	}
}

// TestTicketAndSessions: what a ticket does to a browser that is signed in
// already, what its session may not do, and the limit.
func TestTicketAndSessions(t *testing.T) {
	home := t.TempDir()
	makeAccount(t, home, "acc", "Наш документ")
	makeAccount(t, home, "other", "Чужой документ")
	clk := &clock{t: time.Now()}
	ts, reg, _ := serviceAt(t, home, &outbox{}, nil, clk.now)
	ctx := context.Background()
	ourKey, theirKey := key(t, home, "acc"), key(t, home, "other")
	if err := reg.SetEmail(ctx, "owner@example.org", "acc", clk.now()); err != nil {
		t.Fatal(err)
	}
	site, _ := url.Parse(ts.URL)
	signIn := func(b *browser, session string) {
		b.c.Jar.SetCookies(site, []*http.Cookie{{Name: "lib_session", Value: session, Path: "/"}})
	}

	// A browser signed in by a letter keeps that session: the same account.
	letter, _ := reg.NewSession(ctx, "owner@example.org", clk.now())
	b := newBrowser(t, ts.URL)
	signIn(b, letter)
	_, address := askTicket(t, ts.URL, ourKey, `{"next": "/inbox"}`)
	if status, loc, h := b.enter(address); status != 303 || loc != "/inbox" || h.Get("Set-Cookie") != "" {
		t.Errorf("signed in already: %d %q %q", status, loc, h.Get("Set-Cookie"))
	}
	if _, _, page := b.do("GET", "/", nil); !strings.Contains(page, "owner@example.org") {
		t.Error("the session from a letter was replaced")
	}
	// The ticket is spent all the same.
	if _, loc, _ := newBrowser(t, ts.URL).enter(address); loc != "/" {
		t.Errorf("a ticket spent by a signed-in browser works again: %q", loc)
	}

	// A browser in another account moves to the ticket's account, and its
	// old session is over.
	_, address = askTicket(t, ts.URL, theirKey, `{}`)
	if status, loc, h := b.enter(address); status != 303 || loc != "/" || !strings.Contains(h.Get("Set-Cookie"), "lib_session=") {
		t.Errorf("another account's ticket: %d %q %q", status, loc, h.Get("Set-Cookie"))
	}
	if _, _, page := b.do("GET", "/", nil); !strings.Contains(page, "аккаунт other") || strings.Contains(page, "owner@example.org") {
		t.Error("the browser did not move to the ticket's account")
	}
	if _, err := reg.Session(ctx, letter, clk.now()); err == nil {
		t.Error("the replaced session lives on")
	}

	// A session from a ticket allows no assistant with a button: the key
	// must not hand out further access. The page asks for the e-mail.
	c, err := reg.RegisterClient(ctx, "Claude", []string{"https://claude.ai/api/mcp/auth_callback"}, false, clk.now())
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"response_type": {"code"}, "client_id": {c.ID}, "redirect_uri": {c.RedirectURIs[0]},
		"code_challenge": {"abc"}, "code_challenge_method": {"S256"}}
	if _, _, page := b.do("GET", "/oauth/authorize?"+q.Encode(), nil); strings.Contains(page, "Вы вошли как") || !strings.Contains(page, `name="email"`) {
		t.Errorf("the authorization page for a ticket session: %s", page)
	}
	q.Set("action", "allow")
	if _, loc, _ := b.do("POST", "/oauth/authorize", q); strings.Contains(loc, "code=") || !strings.HasPrefix(loc, "/oauth/authorize?") {
		t.Errorf("a ticket session allowed an assistant: %q", loc)
	}

	// Logging out ends it like any session.
	if code, loc, _ := b.do("POST", "/logout", url.Values{}); code != 303 || loc != "/login" {
		t.Errorf("logout: %d %q", code, loc)
	}
	if code, loc, _ := b.do("GET", "/", nil); code != 303 || loc != "/login" {
		t.Errorf("after logout: %d %q", code, loc)
	}

	// The limit: per account, gone with the minute.
	clk.add(time.Hour)
	for i := 0; i < users.TicketsPerMinute; i++ {
		if code, _ := askTicket(t, ts.URL, ourKey, `{}`); code != 200 {
			t.Fatalf("ticket %d: %d", i+1, code)
		}
	}
	if code, address := askTicket(t, ts.URL, ourKey, `{}`); code != 429 || address != "" {
		t.Errorf("over the limit: %d %q", code, address)
	}
	if code, _ := askTicket(t, ts.URL, theirKey, `{}`); code != 200 {
		t.Errorf("another account under our limit: %d", code)
	}
	clk.add(time.Minute)
	if code, _ := askTicket(t, ts.URL, ourKey, `{}`); code != 200 {
		t.Errorf("after the minute: %d", code)
	}

	// A new key: the old one gets no ticket.
	fresh := key(t, home, "acc")
	if code, _ := askTicket(t, ts.URL, ourKey, `{}`); code != 401 {
		t.Errorf("the replaced key: %d", code)
	}
	if code, _ := askTicket(t, ts.URL, fresh, `{}`); code != 200 {
		t.Errorf("the new key: %d", code)
	}
}
