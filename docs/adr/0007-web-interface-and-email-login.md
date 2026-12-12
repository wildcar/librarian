# ADR-0007: Web interface and e-mail login for people and assistants

**Status:** Accepted (2026-10-21); since 2026-12-05 the service lives at `lib.iishu.ru` and sends from `library@iishu.ru` (the names below are those of the day of the decision); amended 2026-12-12 by "Entry by the account's key"
**Date:** 2026-10-21
**Deciders:** wildcar
**Scope:** service-level user registry, `librarian serve` (web pages, OAuth endpoints, background pipeline), mail sending, Apache vhost `lib.wildcar.ru`, ADR-0004 (authentication, intake channels)

---

## Context

Today the only way in is the MCP endpoint with a per-account Bearer token, created by
`librarian token create` and pasted into the assistant by hand. Documents enter only
through `librarian ingest` over a server folder, and the pipeline (extract → split →
digest → date → index) is started by hand, command by command.

The owner wants (2026-10-21):

- a web interface next to MCP: upload files (a server folder, files dropped into the
  page, a cloud link) and browse a virtual tree of documents;
- login by e-mail, the account named by its e-mail, the same scheme for the web and for
  assistants: an assistant without a token gives the account's e-mail, the service
  mails a link, the owner clicks it, the assistant is in; the letter says which
  assistant asked.

ADR-0004 put a web UI aside (the owner talks to the archive through an assistant) and
OAuth «later». Both arrive now: the web for intake and overview, the assistant stays the
way to ask questions.

Constraints found on the host:

- MCP clients (claude.ai, ChatGPT, Claude Code) connect only through the MCP
  authorization spec: OAuth 2.1 with PKCE, dynamic client registration, discovery by
  `/.well-known` metadata. Without a token they get 401 and open the authorization page
  in a browser; they never call a tool before that, so the e-mail cannot be passed as a
  tool argument.
- The Go MCP SDK (v1.8.0) has the resource-server side (`auth.RequireBearerToken`,
  protected resource metadata) and the metadata types; the authorization endpoints are
  ours to write.
- Postfix runs on the host (`myhostname = mail.wildcar.ru`) and accepts mail from
  localhost; outbound port 25 is open and mail to mail.ru has been delivered. But
  `wildcar.ru` has no SPF, DKIM, DMARC or MX record, and the address 95.165.109.250 has
  no reverse DNS (PTR): Gmail rejects mail from addresses without PTR, others tend to
  file such mail as spam.

## Decision

### Users and accounts

A service-level registry `<home>/service.sqlite`, separate from account catalogs:

```
users    (email PRIMARY KEY, account, created)      email lower-cased; account = directory id
logins   (hash, email, purpose, client_id, created, expires, used, state)
sessions (hash, email, created, expires, last_seen) web sessions; since 2026-12-12 also account, see below
clients  (client_id, secret_hash, name, redirect_uris, created)  dynamic registrations
codes    (hash, request, email, expires, used, grant_id)          5 minutes, one use
grants   (id, client_id, email, host, created, last_used, revoked) one per connected assistant
tokens   (hash, grant_id, kind, expires, used)                    kind: access | refresh
```

The account directory keeps its short id (`sergey`); the e-mail is the login and is
bound to the account by the administrator: `librarian account create <id> --email …` or
`librarian account email <id> <e-mail>` (`account unbind`, `account list`). Nobody creates an account by entering an
e-mail: a stranger's e-mail gets the same «letter sent» page and no letter (no account
enumeration, no OCR spend by strangers). The table allows several e-mails per account
for a family later.

Only hashes of secrets are stored (links, sessions, tokens), as with today's tokens.

### The login letter

One mechanism for both doors:

1. The person enters the e-mail (web login page, or the authorization page an
   assistant opened).
2. The service mails a one-time link, valid 15 minutes. The letter says what is asked:
   «вход в веб-интерфейс» or «ассистент «Claude» (claude.ai) просит доступ к
   библиотеке», plus the time and the browser/IP of the request.
3. The link opens a page with a button «Разрешить» / «Войти». A plain GET grants
   nothing: mail scanners open links in letters by themselves.
4. The page that waits in the original browser notices the confirmation (polling) and
   continues there: a web session cookie, or the redirect back to the assistant with
   an authorization code. So the letter may be opened on a phone while the assistant
   runs on a computer.

Rate limits per e-mail and per IP keep the form from being used to flood a mailbox.

### MCP: OAuth 2.1, the service as its own authorization server

- `/.well-known/oauth-protected-resource` and `/.well-known/oauth-authorization-server`
  metadata; 401 on `/mcp` carries `WWW-Authenticate` with the metadata address.
- `/oauth/register` — dynamic client registration; `client_name` and the redirect
  host are what the letter shows. The name is self-declared, so the letter shows the
  redirect host next to it (`claude.ai`), which the client cannot fake.
- `/oauth/authorize` — the e-mail form and the letter above; PKCE S256 required. A
  browser that already has a web session gets one «Разрешить» button instead of a letter:
  that session came from a letter. An unregistered redirect gets an error page, never a
  redirect.
- `/oauth/token` — code exchange and refresh. Access tokens live 1 hour, refresh tokens
  90 days and rotate on use. A code or refresh token used twice revokes the connection.
  Public clients (PKCE only) and confidential ones (a secret) are both accepted; loopback
  redirects match on any port (RFC 8252).
- The web page «Ассистенты» lists the connected clients (name, host, last use) and
  revokes them.
- The client's name goes into the refinement log: `update_document` records «ассистент
  Claude» rather than just «assistant».

Static tokens (`librarian token create`) stay for scripts and for clients without
OAuth; they are accepted on `/mcp` next to OAuth tokens.

### Web interface

Inside `librarian serve`, on the same address: `/mcp` and `/oauth/*` as above,
everything else the web. Server-rendered Go templates with a little JavaScript,
embedded in the binary: no build step, no separate frontend. Pages:

- **Документы** — the virtual tree: levels built from the catalog, not from folders.
  The owner picks the levels from person, year and any characteristic key («Человек ›
  Год» by default, «Тема › Человек» and so on, owner's choice 2026-10-21); a document
  with several values on a level appears under each, and documents without one sit in a
  «нет …» branch of that level. A document page
  shows the summary, the essential text, the date with its source, persons,
  characteristics, batches and open checks; the owner sees the original.
- **Загрузить** — three sources, each making a batch (ADR-0006) with persons and
  characteristics given in the same form as `ingest`:
  - a server folder, chosen only inside the roots the administrator allowed for the
    account (`librarian account root add|remove|list <id> [path]`, kept in the account's
    `roots` file); a path is resolved with its symbolic links before the check, so
    neither `..` nor a link leads out; the web never browses the rest of the server. The
    worker takes the folder like `ingest` (same batch rules, shared code) and the files
    stay where they are;
  - files dropped into the page (size limit per file and per request), kept in the
    account's store, since they have no other source (ADR-0004);
  - a public cloud link: Yandex Disk and Nextcloud shares (files and folders), a Google
    Drive file; the downloaded originals are kept too, because links die.
- **Пачки** — batches, their labels, processing progress and cost.
- **Ассистенты** — connected assistants and static tokens.

### Processing in the background

`serve` runs a worker that takes new originals of every account through the whole
pipeline (extract → split → digest → date → index), one account at a time, after an
upload and every hour, and shows progress per batch. When the OCR estimate of what waits
exceeds `LIBRARIAN_AUTO_LIMIT_USD` ($1 by default), the account waits for the owner's
«Обработать» in the web; the approval covers that run only. The same runner is
`librarian run --account A` for the CLI. A lock file (`flock`) per account keeps a CLI
run and the worker from doing the same work twice.

### Mail

The service hands letters to the local Postfix (`SMTP_ADDR=127.0.0.1:25`, no login,
`MAIL_FROM=library@wildcar.ru`; settings in `librarian.env`, so an outside relay can
replace it later without code changes). `wildcar.ru` becomes a proper sender (owner's
choice, 2026-10-21):

- SPF `v=spf1 ip4:95.165.109.250 -all`, DKIM signing by OpenDKIM in Postfix, DMARC
  `p=none` with reports at first, MX `mail.wildcar.ru`;
- PTR `95.165.109.250 → mail.wildcar.ru`, set by the provider of the address — without
  it Gmail refuses the letter whatever SPF and DKIM say.

When a letter does not arrive, the administrator prints a one-time link
(`librarian login-link <e-mail>`): whoever opens it and presses the button logs in, so
a lost letter never locks the owner out.

### Entry by the account's key (2026-12-12)

The owner's request: a person signed in to «ИИшечка» entered the library a second time,
by a letter; and since «ИИшечка» lets a person change their e-mail, that e-mail and the
one bound here drift apart. «ИИшечка» keeps each person's account key (`lib_…`) and now
trades it for a one-time ticket. The contract is fixed on its side first (`../agentish`
commit `f47c2cb`, its SPEC §4.4) and is repeated in SPEC 1a here; one side does not
change it alone.

- `POST /login/ticket` on the listener of `/mcp`, `Authorization: Bearer <account key>`,
  body `{"next": "<local path>"}` → `{"url": "<public>/login/enter?t=<ticket>",
  "expires_in": 60}`. Only account keys are taken. An assistant's OAuth token is
  refused: an assistant allowed to read documents must not be able to make itself a
  session on the site, where documents are deleted and its own edits confirmed. For the
  same reason the ticket is plain HTTP and not an MCP tool.
- `GET /login/enter?t=<ticket>` opens the session and redirects to `next`. Unlike the
  link in a letter, this GET grants the login at once: the address never travels by
  mail, it is the target of a redirect «ИИшечка» makes for a person it has
  authenticated, it lives a minute and works once. A dead ticket leads to the front
  page and the usual login; the person loses nothing but the shortcut.
- `next` is checked when the ticket is issued and stored with it, so the address in the
  browser carries the ticket alone and cannot be edited into a redirect elsewhere.

Decided here (left to this side by the contract):

- **A session holds the account, not an e-mail.** A ticket is issued to an account, and
  the accounts of «ИИшечка» users need no e-mail here at all. `sessions` gets a nullable
  `account`: set (with an empty e-mail) for a session from a ticket, NULL for a session
  from a letter, which still follows its e-mail's binding on every request. The
  alternative, opening the session on one of the account's e-mails, would have refused
  (409) exactly the people the ticket is for, shown an e-mail that took no part in the
  login, and ended the session when that e-mail is unbound. So 409 is never answered.
- **What such a session may do.** Everything a session from a letter does, except
  allowing an assistant with one button on `/oauth/authorize`: that button rests on
  "this session came from a letter", and connections are kept by e-mail. Such a person
  is asked for the e-mail and gets the letter.
- **A browser that is signed in already.** The same account: the session stays (it may
  be one from a letter, which can do more), the ticket is spent. Another account: the
  browser moves to the ticket's account and the old session is ended, so a shared
  family computer follows whoever is signed in to «ИИшечка».
- **Limit.** 20 tickets a minute per account, then 429; «ИИшечка» treats that as "no
  ticket" and sends the person to the plain address, where a session usually exists by
  then. Dead tickets are deleted on the next issue.
- **Revocation.** `librarian token create` replaces the key and ends the tickets and
  the sessions the old key opened; sessions from letters stay.
- **Trace.** The service log records every entry by a ticket (account, IP, browser)
  and every dead ticket; «Ассистенты» tells the owner under «Постоянный токен» that
  the token also opens the site from an application. The library does not know the
  application's name, so it does not claim the entry came from «ИИшечка». The header
  shows «аккаунт <id>» where a letter session shows the e-mail.

### Order of work

1. Registry, mail, web login by letter, an empty web with the account's documents as a
   list.
2. The virtual tree and the document page.
3. OAuth for MCP and the «Ассистенты» page.
4. Background pipeline (`librarian run`), then uploads: files, server folder, cloud
   links.

## Open questions

- Whether the provider sets the PTR record; if not, an outside relay with a login.
- Several people per account (a family, each with their own e-mail): allowed by the
  table, not designed further yet.

## Consequences

- An assistant is connected by entering the address and the owner's e-mail; no token
  is copied by hand. Each assistant has its own revocable access, and its edits are
  signed with its name.
- The service gains an authorization server: more code to keep correct (PKCE, code
  reuse, redirect URI matching, token rotation). It stays small because there is one
  identity provider (the letter) and no third-party login.
- Access depends on mail delivery; static tokens and the CLI remain as the way in when
  mail fails.
- Uploads make the service store originals for the first time and spend model money
  without the administrator at the console; the cost limit per batch and the
  admin-only accounts bound that.
- The web reads only the account of the session (its e-mail's account, or since
  2026-12-12 the account a ticket was issued to), through the same per-account catalog
  as MCP; isolation (ADR-0004) does not change.
- Since 2026-12-12 the account key is worth more than before: besides the documents
  over MCP it opens the site, where documents are deleted, assistants' edits confirmed
  and files uploaded. Whoever holds the key is the owner. «ИИшечка» keeps the keys in
  its database in the clear (its ADR-0007); a leak there is answered by
  `librarian token create`, which also ends the sessions the key opened.
- A ticket address opened in somebody else's browser signs that browser in to the
  ticket's account (and out of its own). Only a holder of an account key can make one,
  keys are issued by the administrator, and the address dies in a minute; accepted.

## Alternatives considered

- **A login tool inside MCP** (the assistant calls `login(email)` and gets a token) —
  clients do not call tools before they are authorized and do not store tokens a tool
  returns; it would also put the token into the chat.
- **Third-party login (Google, Yandex ID)** — no letters to deliver, but ties the
  library to an outside account and the owner asked for e-mail.
- **Codes typed by hand instead of links** — works when mail is opened on another
  device, but the waiting page already covers that, and a link is one tap.
- **A separate frontend (SPA)** — a build toolchain and an API layer for a handful of
  pages; server-rendered templates are enough.
- **A ticket as an MCP tool** (2026-12-12) — every assistant connected to the account
  could then turn its access to the documents into a session on the site.
- **A session on one of the account's e-mails for an entry by a ticket** (2026-12-12) —
  no schema change, but an account without an e-mail could not be entered (409), and
  the e-mails here are exactly what drifts from «ИИшечка».
- **Open registration by e-mail** — anyone could create an account and spend OCR money
  on the owner's router key.
