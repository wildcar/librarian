// Package web is the owner's web interface (ADR-0007): login by a letter or
// by a ticket an application got for the account's key, the virtual tree of
// documents and the document page. Each page reads only the session's
// account, through the same per-account catalog as MCP.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/wildcar/librarian/internal/account"
	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/mail"
	"github.com/wildcar/librarian/internal/pages"
	"github.com/wildcar/librarian/internal/pipeline"
	"github.com/wildcar/librarian/internal/users"
)

//go:embed templates/*.html
var files embed.FS

const (
	sessionCookie = "lib_session"
	waitCookie    = "lib_wait"
)

// Config wires the web interface to the rest of the service.
type Config struct {
	Registry *users.Registry
	Mail     mail.Sender
	Public   string // the address people open, e.g. https://lib.iishu.ru
	Catalog  func(*account.Account) (*catalog.Catalog, error)
	// HasStaticToken says whether the account has a token made by the CLI.
	HasStaticToken func(*account.Account) bool
	// AccountByKey returns the account of an account key (lib_…) and refuses
	// everything else; nil switches tickets off (POST /login/ticket).
	AccountByKey func(key string) (*account.Account, error)
	// Poppler cuts a document out of a multi-document PDF on demand.
	Poppler pages.Poppler
	// Worker processes uploads in the background; nil shows no processing.
	Worker *pipeline.Worker
	Now    func() time.Time
	Log    io.Writer
}

// Server serves the web pages.
type Server struct {
	cfg    Config
	tmpl   *template.Template
	secure bool
	origin string
	log    *log.Logger
}

// New prepares the web interface.
func New(cfg Config) (*Server, error) {
	cfg.Public = strings.TrimRight(cfg.Public, "/")
	u, err := url.Parse(cfg.Public)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("public address %q: need e.g. https://lib.example.org", cfg.Public)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = io.Discard
	}
	t, err := template.New("").Funcs(template.FuncMap{
		"title": Title,
		"date":  shownDate,
		"since": dateSourceLabel,
		"stage": func(s string) string { return stageNames[s] },
		"attrsrc": func(src string) string {
			switch {
			case src == "manual":
				return "задано вами"
			case src == "assistant":
				return "правка ассистента, ждёт подтверждения"
			case src == catalog.SourceModel:
				return "модель прочитала из текста документа"
			case src == catalog.SourceModelGuess:
				return "в документе не написано: модель угадала по содержанию"
			case strings.HasPrefix(src, "batch:"):
				return "от пачки №" + strings.TrimPrefix(src, "batch:")
			}
			return src
		},
		"usd": func(f float64) string { return fmt.Sprintf("$%.2f", f) },
		"since_min": func(t time.Time) string {
			m := int(cfg.Now().Sub(t).Minutes())
			if m < 1 {
				return "меньше минуты"
			}
			return fmt.Sprintf("%d мин", m)
		},
	}).ParseFS(files, "templates/*.html")
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, tmpl: t, secure: u.Scheme == "https", origin: u.Scheme + "://" + u.Host,
		log: log.New(cfg.Log, "web: ", 0)}, nil
}

// Handler serves every web path.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", s.loginForm)
	mux.HandleFunc("POST /login", s.loginStart)
	mux.HandleFunc("GET /login/wait", s.loginWait)
	mux.HandleFunc("GET /login/confirm", s.confirmForm)
	mux.HandleFunc("POST /login/confirm", s.confirm)
	mux.HandleFunc("POST /login/ticket", s.ticket)
	mux.HandleFunc("GET /login/enter", s.enter)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /doc/{id}", s.authed(s.document))
	mux.HandleFunc("GET /doc/{id}/file", s.authed(s.original))
	mux.HandleFunc("POST /doc/{id}/settle", s.authed(s.settle))
	mux.HandleFunc("POST /doc/{id}/delete", s.authed(s.deleteDoc))
	mux.HandleFunc("POST /doc/{id}/persons", s.authed(s.editPersons))
	mux.HandleFunc("POST /doc/{id}/date", s.authed(s.editDate))
	mux.HandleFunc("POST /doc/{id}/attrs", s.authed(s.editAttrs))
	mux.HandleFunc("GET /inbox", s.authed(s.inbox))
	mux.HandleFunc("GET /upload", s.authed(s.uploadForm))
	mux.HandleFunc("POST /upload", s.authed(s.upload))
	mux.HandleFunc("GET /folder", s.authed(s.folder))
	mux.HandleFunc("POST /folder", s.authed(s.takeFolder))
	mux.HandleFunc("GET /batches", s.authed(s.batches))
	mux.HandleFunc("POST /batches/process", s.authed(s.process))
	mux.HandleFunc("GET /assistants", s.authed(s.assistants))
	mux.HandleFunc("POST /assistants/{id}/disconnect", s.authed(s.disconnect))

	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.authServer)
	mux.HandleFunc("GET /.well-known/openid-configuration", s.authServer)
	mux.HandleFunc("OPTIONS /.well-known/", preflight)
	mux.HandleFunc("POST /oauth/register", s.register)
	mux.HandleFunc("OPTIONS /oauth/register", preflight)
	mux.HandleFunc("GET /oauth/authorize", s.authorizeForm)
	mux.HandleFunc("POST /oauth/authorize", s.authorize)
	mux.HandleFunc("POST /oauth/token", s.token)
	mux.HandleFunc("OPTIONS /oauth/token", preflight)
	mux.HandleFunc("GET /{$}", s.authed(s.tree))
	return s.guard(mux)
}

// guard sets the headers every page gets and refuses a form posted from
// another site (the session cookie is SameSite=Lax as well).
func (s *Server) guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		// The confirm link must not leak to other sites; "no-referrer" would
		// also make browsers send "Origin: null" with forms, refused below.
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		// Registration and the token endpoint are called by assistants, often
		// from their own pages; a ticket is asked for by another server with
		// the account's key. No cookie opens anything there.
		api := r.URL.Path == "/oauth/register" || r.URL.Path == "/oauth/token" || r.URL.Path == "/login/ticket"
		if r.Method == http.MethodPost && !api {
			if o := r.Header.Get("Origin"); o != "" && o != s.origin {
				http.Error(w, "чужой источник запроса", http.StatusForbidden)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

// --- session -----------------------------------------------------------------

type viewer struct {
	Email string // empty when the person came by a ticket
	Acc   *account.Account
	Cat   *catalog.Catalog
}

// Name is how the page header names the person. It is the e-mail, or the
// account for a person who came by a ticket.
func (v viewer) Name() string {
	if v.Email != "" {
		return v.Email
	}
	return "аккаунт " + v.Acc.ID
}

func (s *Server) authed(h func(http.ResponseWriter, *http.Request, viewer)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		who, err := s.cfg.Registry.Session(r.Context(), c.Value, s.cfg.Now())
		if errors.Is(err, users.ErrUnknown) {
			s.clear(w, sessionCookie)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		cat, err := s.cfg.Catalog(who.Account)
		if err != nil {
			s.fail(w, err)
			return
		}
		h(w, r, viewer{Email: who.Email, Acc: who.Account, Cat: cat})
	}
}

func (s *Server) set(w http.ResponseWriter, name, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: int(ttl.Seconds()),
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode})
}

func (s *Server) clear(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode})
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, email string) error {
	sess, err := s.cfg.Registry.NewSession(r.Context(), email, s.cfg.Now())
	if err != nil {
		return err
	}
	s.set(w, sessionCookie, sess, users.SessionTTL)
	return nil
}

// --- login -------------------------------------------------------------------

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, "login", map[string]any{})
}

func (s *Server) loginStart(w http.ResponseWriter, r *http.Request) {
	now := s.cfg.Now()
	email, err := users.NormEmail(r.FormValue("email"))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, "login", map[string]any{"Error": "Это не похоже на адрес почты.", "Email": r.FormValue("email")})
		return
	}
	req := users.Request{Purpose: users.PurposeWeb, IP: clientIP(r), Agent: Agent(r.UserAgent())}
	l, err := s.cfg.Registry.StartLogin(r.Context(), email, req, now)
	switch {
	case errors.Is(err, users.ErrUnknown):
		// The same page as for a known address, and no letter: nobody learns
		// which addresses have an account.
		s.log.Printf("login: unknown address from %s", req.IP)
		s.render(w, "sent", map[string]any{"Email": email, "Unknown": true})
		return
	case errors.Is(err, users.ErrTooMany):
		w.WriteHeader(http.StatusTooManyRequests)
		s.render(w, "login", map[string]any{"Error": "Писем на этот адрес было слишком много. Попробуйте через час.", "Email": email})
		return
	case err != nil:
		s.fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.cfg.Mail.Send(ctx, email, "Вход в библиотеку", s.letter(l, req, now)); err != nil {
		s.log.Printf("login letter: %v", err)
		w.WriteHeader(http.StatusBadGateway)
		s.render(w, "login", map[string]any{"Error": "Письмо не ушло. Попробуйте позже.", "Email": email})
		return
	}
	s.set(w, waitCookie, l.Wait, users.LinkTTL)
	s.render(w, "sent", map[string]any{"Email": email})
}

func (s *Server) letter(l users.Login, req users.Request, now time.Time) string {
	host := strings.TrimPrefix(strings.TrimPrefix(s.cfg.Public, "https://"), "http://")
	return fmt.Sprintf(`Здравствуйте!

Кто-то, надеемся, что вы, просит войти в веб-интерфейс библиотеки %s
с адресом %s.

Когда: %s
Откуда: IP %s, %s

Чтобы войти, откройте ссылку и нажмите «Войти»:
%s/login/confirm?t=%s

Ссылка действует 15 минут и срабатывает один раз. Если вы ничего
не запрашивали, просто удалите письмо: без нажатия кнопки никто не войдёт.
`, host, l.Email, now.Local().Format("02.01.2006 15:04 MST"), req.IP, req.Agent, s.cfg.Public, l.Link)
}

// loginWait answers the page that waits for the button in the letter; once
// pressed, this browser gets its session.
func (s *Server) loginWait(w http.ResponseWriter, r *http.Request) {
	out := map[string]string{"state": "expired"}
	if c, err := r.Cookie(waitCookie); err == nil {
		st, tk, err := s.cfg.Registry.Take(r.Context(), c.Value, s.cfg.Now())
		if err != nil {
			s.fail(w, err)
			return
		}
		switch {
		case st == users.Waiting:
			out["state"] = "waiting"
		case st == users.Confirmed:
			to, err := s.finish(w, r, tk)
			if err != nil {
				s.fail(w, err)
				return
			}
			s.clear(w, waitCookie)
			out["state"], out["redirect"] = "ok", to
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}

// finish completes a confirmed login in the browser that asked: a web
// session, or for an assistant the way back to it with a code.
func (s *Server) finish(w http.ResponseWriter, r *http.Request, tk users.Taken) (string, error) {
	if tk.Auth != nil {
		return s.granted(r.Context(), tk.Email, *tk.Auth)
	}
	return "/", s.startSession(w, r, tk.Email)
}

func (s *Server) confirmForm(w http.ResponseWriter, r *http.Request) {
	link := r.URL.Query().Get("t")
	p, err := s.cfg.Registry.Peek(r.Context(), link, s.cfg.Now())
	if err != nil {
		w.WriteHeader(http.StatusGone)
		s.render(w, "message", map[string]any{"Title": "Ссылка не действует",
			"Text": "Она устарела или уже использована. Запросите новое письмо на странице входа."})
		return
	}
	data := map[string]any{"Link": link, "P": p, "When": p.Created.Local().Format("02.01.2006 15:04")}
	if p.Auth != nil {
		c, err := s.cfg.Registry.Client(r.Context(), p.Auth.ClientID)
		if err != nil {
			s.fail(w, err)
			return
		}
		data["Assistant"], data["Host"] = c.Name, users.Host(p.Auth.RedirectURI)
	}
	s.render(w, "confirm", data)
}

// confirm is the button: the login is granted here, never on opening the
// link. The browser that pressed it is logged in too; the one that asked
// learns it on its next poll.
func (s *Server) confirm(w http.ResponseWriter, r *http.Request) {
	p, err := s.cfg.Registry.Confirm(r.Context(), r.FormValue("t"), s.cfg.Now())
	if err != nil {
		w.WriteHeader(http.StatusGone)
		s.render(w, "message", map[string]any{"Title": "Ссылка не действует",
			"Text": "Она устарела или уже использована. Запросите новое письмо на странице входа."})
		return
	}
	if p.Auth == nil {
		if err := s.startSession(w, r, p.Email); err != nil {
			s.fail(w, err)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	// An assistant: the code goes to the browser that asked. When that is
	// this one, continue right here.
	if c, err := r.Cookie(waitCookie); err == nil {
		if st, tk, err := s.cfg.Registry.Take(r.Context(), c.Value, s.cfg.Now()); err == nil && st == users.Confirmed {
			to, err := s.finish(w, r, tk)
			if err != nil {
				s.fail(w, err)
				return
			}
			s.clear(w, waitCookie)
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
	}
	s.render(w, "message", map[string]any{"Title": "Доступ разрешён",
		"Text": "Вернитесь в окно, где вы вводили почту: оно само продолжит подключение ассистента."})
}

// --- entry by the account's key ---------------------------------------------

// ticket trades an account's key for a one-time address that opens a web
// session of that account (ADR-0007, "Entry by the account's key"): an
// application where the person is signed in already sends them there, and no
// letter is needed. Only the account's key is taken. An assistant's OAuth
// token is refused: access to the documents must not turn into a session
// here, which is also why this is plain HTTP and not an MCP tool.
func (s *Server) ticket(w http.ResponseWriter, r *http.Request) {
	answer := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	scheme, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	var a *account.Account
	if s.cfg.AccountByKey != nil && strings.EqualFold(scheme, "Bearer") {
		a, _ = s.cfg.AccountByKey(strings.TrimSpace(key))
	}
	if a == nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		answer(http.StatusUnauthorized, map[string]string{"error": "invalid_token"})
		return
	}
	var in struct {
		Next string `json:"next"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err == nil && len(strings.TrimSpace(string(body))) > 0 {
		err = json.Unmarshal(body, &in)
	}
	if in.Next == "" {
		in.Next = "/"
	}
	if err != nil || !sitePath(in.Next) {
		answer(http.StatusBadRequest, map[string]string{"error": "invalid_request",
			"error_description": `the body is JSON {"next": "/a/path/on/this/site"}; next is optional`})
		return
	}
	t, err := s.cfg.Registry.NewTicket(r.Context(), a.ID, in.Next, s.cfg.Now())
	switch {
	case errors.Is(err, users.ErrTooMany):
		s.log.Printf("login: too many tickets for account %s", a.ID)
		w.Header().Set("Retry-After", "60")
		answer(http.StatusTooManyRequests, map[string]string{"error": "too_many_requests"})
		return
	case err != nil:
		s.fail(w, err)
		return
	}
	answer(http.StatusOK, map[string]any{"url": s.cfg.Public + "/login/enter?t=" + t,
		"expires_in": int(users.TicketTTL.Seconds())})
}

// sitePath says whether next is a path on this site and nothing a browser
// could read as another site: one leading slash, no scheme, no host.
func sitePath(next string) bool {
	if len(next) > 2000 || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		return false
	}
	// Browsers read "\" as "/" and drop tabs and line breaks from an address.
	for _, c := range next {
		if c == '\\' || c < 0x20 || c == 0x7f {
			return false
		}
	}
	u, err := url.Parse(next)
	return err == nil && u.Scheme == "" && u.Host == "" && u.User == nil
}

// enter is where a ticket is spent: the browser gets a session of the
// ticket's account and goes on to the page the ticket names. A bad, used or
// expired ticket leads to the front page, and from there to the usual login.
func (s *Server) enter(w http.ResponseWriter, r *http.Request) {
	// The ticket is in the address: it must not be cached or passed on.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	now := s.cfg.Now()
	id, next, err := s.cfg.Registry.UseTicket(r.Context(), r.URL.Query().Get("t"), now)
	if errors.Is(err, users.ErrUnknown) {
		s.log.Printf("login: a dead ticket from %s", clientIP(r))
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		// A browser already in this account keeps its session: one from a
		// letter can do more (allow an assistant with a button).
		if who, err := s.cfg.Registry.Session(r.Context(), c.Value, now); err == nil && who.Account.ID == id {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		s.cfg.Registry.EndSession(r.Context(), c.Value)
	}
	sess, err := s.cfg.Registry.NewAccountSession(r.Context(), id, now)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.set(w, sessionCookie, sess, users.SessionTTL)
	s.log.Printf("login: account %s entered by a ticket from %s, %s", id, clientIP(r), Agent(r.UserAgent()))
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.cfg.Registry.EndSession(r.Context(), c.Value)
	}
	s.clear(w, sessionCookie)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// --- documents ---------------------------------------------------------------

// levelChip is a characteristic the tree can be grouped by; Href applies the
// grouping with it added (from the pool) or taken out (from the row), so the
// chips work as plain links without scripts too.
type levelChip struct {
	Value, Label, Href string
}

func (s *Server) tree(w http.ResponseWriter, r *http.Request, v viewer) {
	docs, err := v.Cat.Shelf(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	persons, err := v.Cat.Persons(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	labels := map[string]string{}
	for _, p := range persons {
		labels[p.Code] = p.Label
	}
	options := []levelChip{{Value: LevelPerson, Label: "Человек"}, {Value: LevelYear, Label: "Год"}}
	keys := map[string]bool{}
	for _, d := range docs {
		for k := range d.Attrs {
			keys[k] = true
		}
	}
	var sorted []string
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		options = append(options, levelChip{Value: k, Label: k})
	}

	levels := []string{}
	seen := map[string]bool{}
	for _, l := range r.URL.Query()["by"] {
		if l != "" && !seen[l] && (l == LevelPerson || l == LevelYear || keys[l]) {
			levels, seen[l] = append(levels, l), true
		}
	}
	if _, asked := r.URL.Query()["by"]; !asked {
		levels, seen = []string{LevelPerson, LevelYear}, map[string]bool{LevelPerson: true, LevelYear: true}
	}
	byValue := map[string]levelChip{}
	var pool, chosen []levelChip
	for _, o := range options {
		byValue[o.Value] = o
		if !seen[o.Value] {
			o.Href = levelsHref(append(slices.Clone(levels), o.Value))
			pool = append(pool, o)
		}
	}
	for _, l := range levels {
		c := byValue[l]
		c.Href = levelsHref(slices.DeleteFunc(slices.Clone(levels), func(x string) bool { return x == l }))
		chosen = append(chosen, c)
	}
	s.render(w, "tree", map[string]any{
		"V": v, "Root": Build(docs, levels, labels), "Pool": pool, "Chosen": chosen,
	})
}

// levelsHref is the tree grouped by the levels; an empty "by" keeps an empty
// grouping from falling back to the default.
func levelsHref(levels []string) string {
	if len(levels) == 0 {
		return "/?by="
	}
	return "/?" + url.Values{"by": levels}.Encode()
}

type docPage struct {
	ID, Title, Date, Partial, DateSource string
	Persons                              []string
	Attrs                                []catalog.SourcedAttr
	Batches                              []int64
	Review                               []reviewRow
	Assisted                             string
	Summary, Essential                   string
	Verbatim                             []catalog.Page
	Files                                []catalog.SourceFile
	Cut                                  bool // one of several documents of a PDF: it has a PDF of its own
	Siblings                             int  // other documents cut from the same file
	InFolder                             bool // the file also lies in a folder the library does not touch
	Pages                                int
	FirstPage                            int      // in the original, when it is not the first
	FileLinks                            []string // per file: the original, a PDF at the document's page
	Choices                              []personChoice
	ChoicesMade                          bool   // persons were ruled out by hand: no person is a decision
	Redo                                 bool   // the summary is being made again
	DateInput                            string // the date as the owner types it
	ManualDate                           bool   // the owner or an assistant gave the date
	NoDate                               bool   // ...and said there is none
}

// docForm is what an edit form on the document page leaves: which form is
// open, its error and what was typed.
type docForm struct {
	Edit, Error, Date, Reason string
	Attr                      string         // a characteristic as typed
	New                       catalog.Person // a new person as typed
}

func (s *Server) document(w http.ResponseWriter, r *http.Request, v viewer) {
	s.showDocument(w, r, v, r.PathValue("id"), docForm{Edit: r.URL.Query().Get("edit")})
}

func (s *Server) showDocument(w http.ResponseWriter, r *http.Request, v viewer, id string, f docForm) {
	ctx := r.Context()
	d, tx, err := v.Cat.GetDocument(ctx, id)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "message", map[string]any{"V": v, "Title": "Нет такого документа", "Text": "В вашей библиотеке нет документа " + id + "."})
		return
	}
	p := docPage{ID: d.ID, Title: tx.Title, Summary: tx.Summary, Essential: tx.Essential, Pages: d.LastPage - d.FirstPage + 1}
	if p.Title == "" {
		p.Title = Title(tx.Summary)
	}
	if p.Date, p.Partial, p.DateSource, err = v.Cat.DocDateOf(ctx, id); err != nil {
		s.fail(w, err)
		return
	}
	persons, err := v.Cat.Persons(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	labels := map[string]string{}
	for _, pr := range persons {
		labels[pr.Code] = pr.Label
	}
	codes, err := v.Cat.DocPersons(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, c := range codes {
		p.Persons = append(p.Persons, personLabel(c, labels))
	}
	if p.Choices, err = personChoices(ctx, v.Cat, id, persons); err != nil {
		s.fail(w, err)
		return
	}
	if p.ChoicesMade, err = nobodysByChoice(ctx, v.Cat, id); err != nil {
		s.fail(w, err)
		return
	}
	manual, _, ok, err := v.Cat.ManualDate(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	p.ManualDate, p.NoDate = ok, ok && manual == ""
	p.DateInput = typedDate(p.Date, p.Partial)
	if f.Date != "" {
		p.DateInput = f.Date
	}
	if p.Attrs, err = v.Cat.DocAttrSources(ctx, id); err != nil {
		s.fail(w, err)
		return
	}
	if p.Batches, err = v.Cat.DocBatches(ctx, id); err != nil {
		s.fail(w, err)
		return
	}
	items, err := v.Cat.DocReviewItems(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, it := range items {
		p.Redo = p.Redo || it.Text == catalog.RedoReason
	}
	p.Review = reviewRows(id, items)
	if p.Assisted, err = assisted(ctx, v.Cat, id, items); err != nil {
		s.fail(w, err)
		return
	}
	if p.Files, err = v.Cat.SourceFiles(ctx, d.SHA256); err != nil {
		s.fail(w, err)
		return
	}
	ctype, err := v.Cat.OriginalMIME(ctx, d.SHA256)
	if err != nil {
		s.fail(w, err)
		return
	}
	anchor := fileAnchor(ctype, d.FirstPage)
	if anchor != "" {
		p.FirstPage = d.FirstPage
	}
	if p.Cut, err = v.Cat.IsCut(ctx, d); err != nil {
		s.fail(w, err)
		return
	}
	if p.Siblings, err = v.Cat.Siblings(ctx, d); err != nil {
		s.fail(w, err)
		return
	}
	for _, f := range p.Files {
		p.InFolder = p.InFolder || (!f.Uploaded && !f.Missing)
	}
	for i := range p.Files {
		p.FileLinks = append(p.FileLinks, fmt.Sprintf("/doc/%s/file?n=%d%s", id, i, anchor))
	}
	pages, err := v.Cat.Pages(ctx, d.SHA256)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, pg := range pages {
		if pg.Page >= d.FirstPage && pg.Page <= d.LastPage {
			p.Verbatim = append(p.Verbatim, pg)
		}
	}
	if f.Error != "" {
		w.WriteHeader(http.StatusBadRequest)
	}
	s.render(w, "doc", map[string]any{"V": v, "D": p, "F": f})
}

// --- helpers -----------------------------------------------------------------

func (s *Server) render(w http.ResponseWriter, name string, data map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.tmpl.ExecuteTemplate(w, name+".html", data); err != nil {
		s.log.Printf("render %s: %v", name, err)
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	s.log.Printf("error: %v", err)
	http.Error(w, "внутренняя ошибка", http.StatusInternalServerError)
}

// clientIP is the address of the person: behind Apache, the last address it
// appended to X-Forwarded-For (earlier ones come from the client and prove
// nothing).
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if f := r.Header.Get("X-Forwarded-For"); f != "" {
			parts := strings.Split(f, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	return host
}

// Agent names the browser and system for the letter, roughly.
func Agent(ua string) string {
	browser := "неизвестный браузер"
	for _, b := range []struct{ token, name string }{
		{"YaBrowser", "Яндекс Браузер"}, {"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"},
		{"Chrome/", "Chrome"}, {"Safari/", "Safari"}, {"curl/", "curl"},
	} {
		if strings.Contains(ua, b.token) {
			browser = b.name
			break
		}
	}
	for _, o := range []struct{ token, name string }{
		{"Android", "Android"}, {"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Windows", "Windows"},
		{"Mac OS X", "macOS"}, {"Linux", "Linux"},
	} {
		if strings.Contains(ua, o.token) {
			return browser + ", " + o.name
		}
	}
	return browser
}

func shownDate(date, partial string) string {
	switch {
	case date != "":
		return ruDate(date)
	case strings.HasPrefix(partial, "--") && len(partial) == 7:
		return partial[5:7] + "." + partial[2:4] + ", год неизвестен"
	case len(partial) == 7:
		return partial[5:7] + "." + partial[:4]
	case len(partial) == 4:
		return partial + " г."
	}
	return "без даты"
}

func ruDate(d string) string {
	if t, err := time.Parse("2006-01-02", d); err == nil {
		return t.Format("02.01.2006")
	}
	return d
}

func dateSourceLabel(s string) string { return catalog.DateSourceLabel(s) }
