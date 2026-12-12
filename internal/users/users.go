// Package users is the service-level registry (ADR-0007): which e-mail logs
// into which account, the one-time links mailed for a login, the one-time
// tickets an account's key is traded for, and web sessions.
// It lives in <home>/service.sqlite, apart from the account catalogs. Only
// hashes of secrets are stored, as with account tokens.
package users

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/wildcar/librarian/internal/account"
)

// Lifetimes and limits.
const (
	LinkTTL      = 15 * time.Minute
	SessionTTL   = 30 * 24 * time.Hour
	LinksPerHour = 5 // letters per e-mail per hour
	// A ticket is the address an application that holds the account's key
	// sends its signed-in person to (ADR-0007, "Entry by the account's key").
	TicketTTL        = time.Minute
	TicketsPerMinute = 20 // per account; a person follows links slower than this
	PurposeWeb       = "web"
	PurposeDirect    = "direct" // made by the administrator; logs in the browser that opens it
	PurposeMCP       = "mcp"    // an assistant asks for access (OAuth, ADR-0007)
)

// ErrUnknown covers an unknown e-mail, link or session; callers must not tell
// these apart to the client.
var ErrUnknown = errors.New("unknown or expired")

// ErrTooMany is returned when an e-mail asked for too many letters lately, or
// an account for too many tickets.
var ErrTooMany = errors.New("too many login requests, try later")

var schema = []string{
	// 1: users, login links, web sessions.
	`CREATE TABLE users (
		email   TEXT PRIMARY KEY,
		account TEXT NOT NULL,
		created TEXT NOT NULL
	);
	CREATE TABLE logins (
		link_hash TEXT PRIMARY KEY,
		wait_hash TEXT,              -- the browser that asked; NULL for a direct link
		email     TEXT NOT NULL,
		purpose   TEXT NOT NULL,
		ip        TEXT NOT NULL DEFAULT '',
		agent     TEXT NOT NULL DEFAULT '',
		created   TEXT NOT NULL,
		expires   TEXT NOT NULL,
		confirmed TEXT,              -- the owner pressed the button
		taken     TEXT               -- the waiting browser got its session
	);
	CREATE INDEX logins_wait ON logins(wait_hash);
	CREATE INDEX logins_email ON logins(email, created);
	CREATE TABLE sessions (
		hash      TEXT PRIMARY KEY,
		email     TEXT NOT NULL,
		created   TEXT NOT NULL,
		expires   TEXT NOT NULL,
		last_seen TEXT NOT NULL
	);`,
	// 2: OAuth for assistants: registered clients, authorization codes,
	// grants (one per connected assistant) and their tokens.
	`ALTER TABLE logins ADD COLUMN oauth TEXT;  -- JSON AuthRequest of an assistant
	CREATE TABLE clients (
		client_id     TEXT PRIMARY KEY,
		secret_hash   TEXT,                   -- NULL for a public client (PKCE only)
		name          TEXT NOT NULL,
		redirect_uris TEXT NOT NULL,          -- JSON array
		created       TEXT NOT NULL
	);
	CREATE TABLE codes (
		hash      TEXT PRIMARY KEY,
		request   TEXT NOT NULL,              -- JSON AuthRequest
		email     TEXT NOT NULL,
		expires   TEXT NOT NULL,
		used      TEXT,
		grant_id  INTEGER
	);
	CREATE TABLE grants (
		id        INTEGER PRIMARY KEY,
		client_id TEXT NOT NULL REFERENCES clients(client_id),
		email     TEXT NOT NULL,
		host      TEXT NOT NULL,              -- the redirect host, which the client cannot fake
		created   TEXT NOT NULL,
		last_used TEXT,
		revoked   TEXT
	);
	CREATE TABLE tokens (
		hash     TEXT PRIMARY KEY,
		grant_id INTEGER NOT NULL REFERENCES grants(id),
		kind     TEXT NOT NULL,               -- access | refresh
		expires  TEXT NOT NULL,
		used     TEXT                         -- a refresh token is used once
	);
	CREATE INDEX tokens_grant ON tokens(grant_id);`,
	// 3: entry by the account's key. A ticket is issued to an account, not to
	// an e-mail, so the session it opens holds the account itself: its e-mail
	// is empty and its account is set. A session from a letter keeps the
	// account NULL and follows its e-mail's binding, as before.
	`ALTER TABLE sessions ADD COLUMN account TEXT;
	CREATE INDEX sessions_account ON sessions(account);
	CREATE TABLE tickets (
		hash    TEXT PRIMARY KEY,
		account TEXT NOT NULL,
		next    TEXT NOT NULL,           -- the page to land on, a local path
		created TEXT NOT NULL,
		expires TEXT NOT NULL,
		used    TEXT
	);
	CREATE INDEX tickets_account ON tickets(account, expires);`,
}

// Registry is the opened service registry.
type Registry struct {
	db   *sql.DB
	home string
}

// Open opens or creates the registry under the data root.
func Open(home string) (*Registry, error) {
	path := filepath.Join(home, "service.sqlite")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open registry: %w", err)
	}
	db.SetMaxOpenConns(1)
	r := &Registry{db: db, home: home}
	if err := r.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	// E-mails are personal data: the registry is the service user's alone.
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(f, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			db.Close()
			return nil, err
		}
	}
	return r, nil
}

// Close closes the registry.
func (r *Registry) Close() error { return r.db.Close() }

func (r *Registry) migrate(ctx context.Context) error {
	var v int
	if err := r.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return fmt.Errorf("read registry version: %w", err)
	}
	for i := v; i < len(schema); i++ {
		tx, err := r.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, schema[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrate registry to %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// NormEmail checks an address and returns it lower-cased, without a display name.
func NormEmail(s string) (string, error) {
	a, err := mail.ParseAddress(strings.TrimSpace(s))
	if err != nil || a.Name != "" || !strings.Contains(a.Address, "@") {
		return "", fmt.Errorf("invalid e-mail %q", s)
	}
	return strings.ToLower(a.Address), nil
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func secret() (string, string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	s := base64.RawURLEncoding.EncodeToString(buf)
	return s, hash(s), nil
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// SetEmail binds an e-mail to an existing account; an e-mail logs into one
// account only, so binding it again moves it.
func (r *Registry) SetEmail(ctx context.Context, email, accountID string, at time.Time) error {
	email, err := NormEmail(email)
	if err != nil {
		return err
	}
	if _, err := account.Open(r.home, accountID); err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO users (email, account, created) VALUES (?, ?, ?)
		ON CONFLICT(email) DO UPDATE SET account = excluded.account`, email, accountID, stamp(at))
	return err
}

// RemoveEmail unbinds an e-mail and ends its sessions.
func (r *Registry) RemoveEmail(ctx context.Context, email string) error {
	email, err := NormEmail(email)
	if err != nil {
		return err
	}
	res, err := r.db.ExecContext(ctx, `DELETE FROM users WHERE email = ?`, email)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %s", ErrUnknown, email)
	}
	_, err = r.db.ExecContext(ctx, `DELETE FROM sessions WHERE email = ?`, email)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `DELETE FROM logins WHERE email = ?`, email)
	return err
}

// User is an e-mail and its account.
type User struct {
	Email, Account string
}

// Users lists the bound e-mails.
func (r *Registry) Users(ctx context.Context) ([]User, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT email, account FROM users ORDER BY account, email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.Email, &u.Account); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Account opens the account an e-mail logs into.
func (r *Registry) Account(ctx context.Context, email string) (*account.Account, error) {
	var id string
	err := r.db.QueryRowContext(ctx, `SELECT account FROM users WHERE email = ?`, email).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnknown
	}
	if err != nil {
		return nil, err
	}
	return account.Open(r.home, id)
}

// Request describes who asked for a letter, for the letter itself.
type Request struct {
	Purpose string
	IP      string
	Agent   string
	Auth    *AuthRequest // for PurposeMCP
}

// Login is a started login: Link goes into the letter, Wait stays with the
// browser that asked.
type Login struct {
	Email   string
	Link    string
	Wait    string
	Expires time.Time
}

// StartLogin makes a one-time link for a known e-mail. For an unknown one it
// returns ErrUnknown, and the caller shows the same page without a letter.
func (r *Registry) StartLogin(ctx context.Context, email string, req Request, at time.Time) (Login, error) {
	email, err := NormEmail(email)
	if err != nil {
		return Login{}, err
	}
	if _, err := r.Account(ctx, email); err != nil {
		return Login{}, ErrUnknown
	}
	var recent int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM logins WHERE email = ? AND created > ?`,
		email, stamp(at.Add(-time.Hour))).Scan(&recent); err != nil {
		return Login{}, err
	}
	if recent >= LinksPerHour {
		return Login{}, ErrTooMany
	}
	link, linkHash, err := secret()
	if err != nil {
		return Login{}, err
	}
	l := Login{Email: email, Link: link, Expires: at.Add(LinkTTL)}
	var waitHash any
	if req.Purpose != PurposeDirect {
		wait, h, err := secret()
		if err != nil {
			return Login{}, err
		}
		l.Wait, waitHash = wait, h
	}
	var oauth any
	if req.Auth != nil {
		js, err := json.Marshal(req.Auth)
		if err != nil {
			return Login{}, err
		}
		oauth = string(js)
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO logins (link_hash, wait_hash, email, purpose, ip, agent, created, expires, oauth)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, linkHash, waitHash, email, req.Purpose, req.IP, req.Agent, stamp(at), stamp(l.Expires), oauth)
	if err != nil {
		return Login{}, err
	}
	// Old links are of no use to anyone.
	_, err = r.db.ExecContext(ctx, `DELETE FROM logins WHERE expires < ?`, stamp(at.Add(-24*time.Hour)))
	return l, err
}

// Pending is what the confirmation page shows about a link before the button.
type Pending struct {
	Email   string
	Purpose string
	IP      string
	Agent   string
	Created time.Time
	Auth    *AuthRequest // what an assistant asked for
}

func (r *Registry) live(ctx context.Context, link string, at time.Time) (Pending, error) {
	var p Pending
	var created string
	var confirmed, oauth sql.NullString
	// A link dies with its e-mail's binding.
	err := r.db.QueryRowContext(ctx, `SELECT email, purpose, ip, agent, created, confirmed, oauth FROM logins
		WHERE link_hash = ? AND expires > ? AND email IN (SELECT email FROM users)`, hash(link), stamp(at)).Scan(&p.Email, &p.Purpose, &p.IP, &p.Agent, &created, &confirmed, &oauth)
	if errors.Is(err, sql.ErrNoRows) || confirmed.Valid {
		return Pending{}, ErrUnknown
	}
	if err != nil {
		return Pending{}, err
	}
	p.Created, _ = time.Parse(time.RFC3339, created)
	if p.Auth, err = parseAuth(oauth); err != nil {
		return Pending{}, err
	}
	return p, nil
}

func parseAuth(s sql.NullString) (*AuthRequest, error) {
	if !s.Valid {
		return nil, nil
	}
	var a AuthRequest
	if err := json.Unmarshal([]byte(s.String), &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// Peek shows a link's request without using it: opening the letter's link
// grants nothing, since mail scanners open links on their own.
func (r *Registry) Peek(ctx context.Context, link string, at time.Time) (Pending, error) {
	return r.live(ctx, link, at)
}

// Confirm uses a link (the owner pressed the button) and returns what it was for.
func (r *Registry) Confirm(ctx context.Context, link string, at time.Time) (Pending, error) {
	p, err := r.live(ctx, link, at)
	if err != nil {
		return Pending{}, err
	}
	res, err := r.db.ExecContext(ctx, `UPDATE logins SET confirmed = ? WHERE link_hash = ? AND confirmed IS NULL`, stamp(at), hash(link))
	if err != nil {
		return Pending{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Pending{}, ErrUnknown
	}
	return p, nil
}

// Taken is a confirmed login as the waiting browser receives it.
type Taken struct {
	Email string
	Auth  *AuthRequest // an assistant's request, to answer with a code
}

// WaitState is what the waiting browser learns when it asks.
type WaitState int

const (
	Waiting WaitState = iota
	Confirmed
	Expired
)

// Take tells the waiting browser whether its login was confirmed; the first
// time it was, it returns the e-mail and marks the login taken.
func (r *Registry) Take(ctx context.Context, wait string, at time.Time) (WaitState, Taken, error) {
	var email, expires string
	var confirmed, taken, oauth sql.NullString
	err := r.db.QueryRowContext(ctx, `SELECT email, expires, confirmed, taken, oauth FROM logins WHERE wait_hash = ?
		AND email IN (SELECT email FROM users)`, hash(wait)).Scan(&email, &expires, &confirmed, &taken, &oauth)
	if errors.Is(err, sql.ErrNoRows) {
		return Expired, Taken{}, nil
	}
	if err != nil {
		return Expired, Taken{}, err
	}
	switch {
	case taken.Valid:
		return Expired, Taken{}, nil
	case confirmed.Valid:
		res, err := r.db.ExecContext(ctx, `UPDATE logins SET taken = ? WHERE wait_hash = ? AND taken IS NULL`, stamp(at), hash(wait))
		if err != nil {
			return Expired, Taken{}, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return Expired, Taken{}, nil
		}
		auth, err := parseAuth(oauth)
		if err != nil {
			return Expired, Taken{}, err
		}
		return Confirmed, Taken{Email: email, Auth: auth}, nil
	case expires <= stamp(at):
		return Expired, Taken{}, nil
	}
	return Waiting, Taken{}, nil
}

// NewSession starts a web session for an e-mail and returns its cookie value.
func (r *Registry) NewSession(ctx context.Context, email string, at time.Time) (string, error) {
	return r.newSession(ctx, email, nil, at)
}

// NewAccountSession starts a web session of the account itself, for a person
// who came by a ticket: no e-mail took part in that login.
func (r *Registry) NewAccountSession(ctx context.Context, accountID string, at time.Time) (string, error) {
	if _, err := account.Open(r.home, accountID); err != nil {
		return "", err
	}
	return r.newSession(ctx, "", accountID, at)
}

func (r *Registry) newSession(ctx context.Context, email string, accountID any, at time.Time) (string, error) {
	s, h, err := secret()
	if err != nil {
		return "", err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO sessions (hash, email, account, created, expires, last_seen) VALUES (?, ?, ?, ?, ?, ?)`,
		h, email, accountID, stamp(at), stamp(at.Add(SessionTTL)), stamp(at))
	if err != nil {
		return "", err
	}
	_, err = r.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires < ?`, stamp(at))
	return s, err
}

// Holder is who a live web session belongs to.
type Holder struct {
	Email   string // empty when the account's key opened the session (a ticket)
	Account *account.Account
}

// Session returns the holder of a live session and extends it. A session from
// a letter follows its e-mail: it opens the account the e-mail is bound to
// now, and none once the e-mail is unbound.
func (r *Registry) Session(ctx context.Context, s string, at time.Time) (Holder, error) {
	var email string
	var id sql.NullString
	err := r.db.QueryRowContext(ctx, `SELECT s.email, COALESCE(s.account, u.account) FROM sessions s
		LEFT JOIN users u ON u.email = s.email
		WHERE s.hash = ? AND s.expires > ?`, hash(s), stamp(at)).Scan(&email, &id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !id.Valid) {
		return Holder{}, ErrUnknown
	}
	if err != nil {
		return Holder{}, err
	}
	a, err := account.Open(r.home, id.String)
	if err != nil {
		return Holder{}, ErrUnknown
	}
	_, err = r.db.ExecContext(ctx, `UPDATE sessions SET last_seen = ?, expires = ? WHERE hash = ?`,
		stamp(at), stamp(at.Add(SessionTTL)), hash(s))
	return Holder{Email: email, Account: a}, err
}

// EndSession logs a session out.
func (r *Registry) EndSession(ctx context.Context, s string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE hash = ?`, hash(s))
	return err
}

// EndKeySessions ends what the account's key opened: its unused tickets and
// the sessions that came from tickets. Called when the key is replaced, so an
// old key leaves nothing behind. Sessions from letters stay.
func (r *Registry) EndKeySessions(ctx context.Context, accountID string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM tickets WHERE account = ?`, accountID); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE account = ?`, accountID)
	return err
}

// NewTicket makes a one-time ticket for the account: whoever opens it within
// TicketTTL gets a web session of the account and lands on next. The caller
// has checked the account's key and that next is a local path.
func (r *Registry) NewTicket(ctx context.Context, accountID, next string, at time.Time) (string, error) {
	if _, err := account.Open(r.home, accountID); err != nil {
		return "", err
	}
	// Dead tickets are of no use; the live ones are the last minute's issue.
	if _, err := r.db.ExecContext(ctx, `DELETE FROM tickets WHERE expires <= ?`, stamp(at)); err != nil {
		return "", err
	}
	var recent int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets WHERE account = ?`, accountID).Scan(&recent); err != nil {
		return "", err
	}
	if recent >= TicketsPerMinute {
		return "", ErrTooMany
	}
	t, h, err := secret()
	if err != nil {
		return "", err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO tickets (hash, account, next, created, expires) VALUES (?, ?, ?, ?, ?)`,
		h, accountID, next, stamp(at), stamp(at.Add(TicketTTL)))
	return t, err
}

// UseTicket spends a ticket and returns its account and the page to land on.
// A ticket works once; an unknown, used or expired one is ErrUnknown.
func (r *Registry) UseTicket(ctx context.Context, ticket string, at time.Time) (accountID, next string, err error) {
	err = r.db.QueryRowContext(ctx, `UPDATE tickets SET used = ? WHERE hash = ? AND used IS NULL AND expires > ?
		RETURNING account, next`, stamp(at), hash(ticket), stamp(at)).Scan(&accountID, &next)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrUnknown
	}
	return accountID, next, err
}
