# librarian — functional & technical specification

Source of truth for *what the product does* and *how it is built*. Keep it in sync
with reality (update before code when the contract changes).

Status: **draft**. Service shape: `docs/adr/0004-service-accounts-persons-mcp.md`, amended on
2026-12-05 by ADR-0008 (own storage, virtual tree, one account per human) and ADR-0009
(interactive intake, one reading, search by meaning); what they decided and is not built
yet is marked ⏳ below. Names and the virtual tree: `docs/filing.md`.

## Purpose

A pedantic librarian as a service. An *account* is one human's library (ADR-0008). It
may also hold documents about other people (a parent, a child, a third party) or about
nobody: whom a document concerns is an ordinary characteristic, and the account's
*persons* are the dictionary of names behind it. Accounts are isolated from each other. Documents arrive as an irregular stream —
files, folders, links to shared cloud folders — and the librarian catalogues every one
of them. The user works with the archive through an MCP server, from any AI assistant
they like. Photos may join later, catalogued where they lie and never copied (ADR-0008).

Analysis combines two kinds of functions:

- **Algorithmic** — anything that can be done well without a neural network:
  hashing, exact and near duplicates, file type by magic bytes, metadata, text
  layer extraction, dates and identifiers by pattern.
- **Model-based** — OCR, splitting scans into documents, classification, summaries,
  entity extraction, chosen by a flexible policy and called through
  [model-router-mcp](https://github.com/wildcar/model-router-mcp).

## Principles

1. Accounts are isolated: separate storage root, separate catalog, separate files.
   No operation can address two accounts (ADR-0004).
2. Originals are never modified or deleted by analysis. Any change to files on
   disk or in the cloud is a plan first (dry run), applied only on confirmation.
3. Every fact about a document carries provenance: which function produced it
   (rule or model id), when, and with what confidence.
4. Algorithmic first, model second: a model is called only when rules cannot
   answer with enough confidence or measurably lose (ADR-0002, ADR-0003). Model cost
   is tracked per account.
5. Processing is idempotent and resumable: a file already analysed (same
   content hash, same pipeline version) is not analysed again.
6. Sources are read-only. The library keeps the original of every document in the
   account's store, laid out for the application; the folders and file names people see
   are virtual, computed from the catalog (ADR-0008). The store and the catalog are the
   only copy: there is no sidecar tree to rebuild them from.
7. Extraction quality beats language purity: an extractor is chosen by measured
   results on real samples, whether it is a Go library, an external tool, a
   Python sidecar or a model through the router.
8. Nothing relies on marks a particular owner happened to make on paper (such as a
   handwritten date); facts come from the document's own content.
9. Least data by default: MCP tools return de-identified summaries; the essential text,
   the verbatim text and the original only on explicit request (ADR-0005).

## Stack

- Go (see `docs/adr/0001-go-as-core-language.md`), one long-running service.
- MCP: `github.com/modelcontextprotocol/go-sdk` — server for users, client for the router.
- Catalog: SQLite per account (`modernc.org/sqlite`, pure Go).
- OCR: `google/gemini-4-hydrogen` through the router, pinned by `model_id`, with the reasoning effort `low` in every call (ADR-0002 round 3, 2026-12-05; before that `google/gemini-4-argon`). One reading only: the tesseract second reading of ADR-0002 left the pipeline on 2026-12-05 and stays in `tools/ocrbench` as a bench instrument (ADR-0009).
- Splitting: one whole-file `chat` call with `google/gemini-4-hydrogen` at reasoning effort `low` (since 2026-12-05; before that `google/gemini-4-argon`), text rules as a cross-check (ADR-0003).
- Text layers: original (reference only), verbatim OCR text, essential text, de-identified summary; essential text and summary by `openai/gpt-6-luna` after rules, with checks (ADR-0005).
- ⏳ Search by meaning: vectors of the essential text from a shared local embedding service on `homesrv`, the one model call that does not go through the router (ADR-0009).
- Bake-off harness for extractors: `tools/ocrbench/` (Python): OCR, splitting, text layers.

## Architecture (sketch)

```
                       ┌──────────────────── account A (isolated) ────────────────────┐
 files, folders,       │ intake → fingerprint → OCR → split → extract facts → index    │
 cloud share links ───►│ queue    sha256, MIME  (02)   (03)   dates, persons,  search  │
 (stream, any time)    │          dedup                       type, summary             │
                       │                    └──────── catalog.sqlite ────────┘         │
                       └────────────────────────────────▲──────────────────────────────┘
                                                        │ account resolved from credential
 AI assistant (any) ──── MCP (Streamable HTTP, HTTPS) ──┘  list_persons, search_documents,
                                                           get_document, get_file, add_document,
                                                           list_inbox / resolve_inbox
 pipeline ──── MCP client ────► model-router-mcp: chat (OCR, split), decide, local/uvdoc
```

## Functional requirements

Accounts and persons

1. ✅ Accounts: create, isolate storage (`internal/account`); per-account Bearer token (`librarian token create`). E-mail login (ADR-0007): `librarian account create --email E <id>` / `account email <id> <e-mail>` / `unbind` / `list` bind e-mails in `<home>/service.sqlite` (0600); only the administrator binds, an unknown address gets the same page and no letter. The web logs in by a letter: a one-time link (15 min, 5 letters an hour per address) opens a page whose button grants the login; the browser that asked polls and gets its session too (30 days, sliding); `librarian login-link <e-mail>` prints a link for when mail fails. OAuth 2.1 for MCP (ADR-0007): the service is its own authorization server — protected resource and server metadata, dynamic registration, `/oauth/authorize` (the letter names the assistant and the host its answer goes to; a logged-in browser gets one button), `/oauth/token` (PKCE S256, access 1 h, refresh 90 days rotating, a reused code or refresh token revokes the connection). `/mcp` takes OAuth tokens and account tokens alike. ⏳ Then: export or delete an account as one directory.
2. ✅ Persons within an account (`librarian person add|list`): code, label, full name, aliases, birth date. `librarian index` links documents by full name, alias or birth date; manual links are never overwritten. By ADR-0008 the account is one human's library: a person is a name in its dictionary, and whom a document concerns is an ordinary characteristic (a document may concern another person or nobody).
2b. ✅ Batches (ADR-0006): what came in at one time. `librarian ingest --person CODE [--name … --label … --birth … --alias …] --attr KEY=VALUE … --batch-label L` labels the batch — an existing person or a new one, and open characteristics (several values per key); `librarian batch list | set` (`--person`, `--no-person`, `--attr`, `--unset KEY[=VALUE]`) changes it later and reindexes. A run makes a batch of the originals new to the account; a labelled run takes every original it saw; a run with nothing new and no labels makes none. `index` gives each document its batches' persons (`method = batch`) and characteristics (`source = batch:<id>`). Precedence manual > batch > rule; a rule finding a person other than the batch's keeps both links and adds a `review` reason. Batches have a kind: `folder` (`ingest`, «Папка»), `upload` («Загрузить») and `link` (a cloud link).
2c. ✅ Manual refinement of one document (`librarian doc set`, `doc show`): `--person` links, `--unlink` / `--no-person` rule a person out, `--attr` adds, `--unset KEY[=VALUE]` rules a value or a whole key out, `--date` (full or partial), `--no-date`, `--clear-date`. Manual facts outrank batches, rules and models; ruled-out persons and values are never derived again by `index`; a manual date replaces the derived one (provenance `manual`, MCP «уточнена владельцем») and silences a rejected-date review. `doc show` prints every fact with its source and the change log. `--reason` goes to the log.
2d. ✅ Refinement by an assistant (MCP `update_document`: add/remove persons and characteristics, date or `none`, `clear_date`; `reason` with the user's words is required). Its facts are marked `assistant`, rank below the owner's and above batches, rules and models, and keep a `review` reason until the owner runs `librarian doc confirm` (they become the owner's) or `doc revert` (they are dropped). An assistant cannot change what the owner set or ruled out by hand; such a change is refused whole. Every refinement, the owner's too, is logged (`doc_changes`).
2a. ⏳ Export a person's documents from one account and import them into another; the copies are independent afterwards. Persons are never shared between accounts.

Intake

3. ✅ Folder intake (`librarian ingest`): skips OS/sync/temporary files and counts them, re-reads only files whose size or mtime changed, flags vanished sources as missing without deleting them, copies every file into the account's store (5). Files, texts and links sent by an assistant through the MCP tool `add_document` (12). ⏳ Then: an upload folder over WebDAV (13); e-mail and Telegram intake.
4. ✅ Public cloud links, read-only (`internal/cloud`, ADR-0007): Yandex Disk files and folders (public REST API, no token), Nextcloud and ownCloud shares `…/s/<token>` (public WebDAV; password-protected shares are not read), Google Drive files, Google Docs as PDF, and folders through Drive's public embedded view (no API key; a page Google may change). Folders are walked down, up to 5000 files; every file is downloaded into the account's store like an upload (links die), files over 100 MB are skipped and named. The worker takes the link like a folder (`pipeline.IngestLink`, batch `kind = link`, `root` = the link; labelled: every file, else only new originals); the log names the service, never the link. ⏳ Then: re-reading a link on a schedule; password-protected shares.
5. ✅ Fingerprint (sha256, MIME by content with extension as a refinement for containers, mismatch reported) and duplicate report (`librarian dupes`) within the account. Catalog keeps one original, many `source_uri`. The library keeps every original in the account's store, `files/<sha[:2]>/<sha><ext>` (ADR-0008): uploads, files fetched from cloud links and, since 2026-12-05, folder files, which intake copies (the folder file is only read; a copy whose bytes changed while read is refused and retried on the next run). The copy is a source of its own (`sources.kept`, migration 24) and is read first; the folder path stays as where the file was found. A folder recorded before that is copied on its next intake (its unchanged files are read once more). `dupes` counts the places a file was found, not the library's copy.

Analysis

6. ✅ Verbatim page text (`librarian extract`): the PDF text layer where it has at least 100 letters, otherwise the page rendered by `pdftoppm` (grayscale JPEG, long side 2000) and read by `google/gemini-4-hydrogen` through the router with `params.reasoning.effort = "low"` (pages read before 2026-12-05 keep their `google/gemini-4-argon` text; nothing is read again); images (JPEG, PNG, TIFF, BMP, GIF, WebP) are scaled the same way, a phone photo turned upright by its EXIF orientation first (`internal/pages/exif.go`). The source is re-hashed before reading; a changed file is an error, not a silent re-read. Pages are stored one by one, so a failed page is retried alone. A page is read once: there is no second reading and no page flag (ADR-0009; until 2026-12-05 tesseract read every OCR page again and a disagreement on print flagged the page; the catalog keeps those columns, nothing reads them). Plain text files (`.txt`, `.md`, `.csv`: content `text/plain`) are stored as they are, UTF-8 or Windows-1251, cut into pages of about 3500 characters at paragraph breaks; no model, no cost. Word and Excel files are read as text the same way (`internal/pages/office.go`, `legacy.go`): .docx in Go (headers once, body with table rows as «cell | cell», footers; deleted text and field codes left out), .xlsx in Go (each sheet under «Лист «name»», a row a line, dates by the cell's number format written ДД.ММ.ГГГГ, 1904 date system honoured), .doc by catdoc, .xls by python3-xlrd (dates likewise); catalog migration 21 sends such files set aside as unsupported back to extraction. Word 6 and 95 keep text in the writer's Windows code page and catdoc takes it for cp1252: output with no Cyrillic and mostly À–ÿ letters is read again as cp1251, and catdoc's «fast-saved» note is dropped (migration 22 re-reads old .doc files and remakes their layers and dates). ⏳ Then: a bench on phone photos and handwriting decides whether photographed pages are flattened first (ADR-0009); ODT/ODS, RTF, archives. Original contract: a vision model via the router plus tesseract, disagreement on print flags the page (ADR-0002); changed by ADR-0009.
7. ✅ Split originals into documents (`librarian split`, `librarian docs`): one-page originals directly; others by one `chat` call with `google/gemini-4-hydrogen` (reasoning effort `low`) over the page text (windows of 30 pages, seams by rules); strong rules that contradict the model send the file to review. Documents get stable ids `<sha256[:16]>-<first page>` (ADR-0003). Each document of a PDF that holds several is also saved as a PDF of its own (ADR-0008, `internal/cut`, stage `cut` after `split`): `cuts/<sha[:2]>/<sha>/<first>-<last>.pdf` in the account's store, the pages copied by `pdfseparate` / `pdfunite`, nothing rendered again. The piece is named by its page range, so a new split is cut again and the pieces of the old one are removed; the original stays in the store. A file that is one document is not cut. The web serves the piece at `/doc/<id>/file` under the standard name `YYYY-MM-DD <Title>.pdf` (`web.FileName`, `docs/filing.md`), cutting it on demand when it is not there yet («Открыть документ»); `?n=<i>` still serves a file of the original.
7a. ⏳ Reassemble documents whose pages are not contiguous and restore page order.
8. ✅ Document date = creation date: when the document was written, issued or signed, not the date of what it refers to (`librarian date`, `internal/dating`, after `digest`, before `index`). One model call (GPT-6 Luna) over the essential text returns the date, a quote and the basis; a date at the end of a record or next to a signature is the creation date even when the form's date field is empty; a year the model dropped is restored from the quote when it holds exactly one matching full date (`stated` — named as the document's date; `event` — the date of what the document records). The quote must occur in the text and hold exactly that date, otherwise the answer is rejected and goes to `review`. A date without a day or a year is kept partial (`YYYY-MM`, `YYYY`, `--MM-DD`), never completed by guessing; date filters treat it as no date. `index` uses the confirmed date (provenance `model:<basis>`); no creation date means no date; until the stage has run, or after a rejection, the summary's first sentence stands in (provenance `summary`). ⏳ Then: sanity checks (device clocks, dates before birth).
9. ⏳ Resolve persons named in a document against the account's persons (aliases, birth date); names read from handwriting are never stored as read.
10. ✅ Characteristics read by the model (`describe`, with the title, one call per document over the summary and the essential text, cut to 6000 characters, where the author's position is; the title and values are checked for the document's names and organisations and the account's persons like a summary, one retry, then a leaking title falls back to the summary's first sentence and a leaking value is dropped; a specialty or organisation written like a name is refused; when the author's specialty is not written but clear from the content the model gives it as a guess, `texts.model_guessed`, `source = model:guess`, shown as «догадка» on the document page and as `guessed` in MCP): `вид`, `специальность`, `организация` (its kind only); stored in `texts.model_attrs`, given by `index` as `doc_attrs` with `source = model` below manual, assistant and batch (a key any of them gave is left to them; a removed value stays removed); the values used so far are shown to the model so documents of one kind share a value. Lists show only characteristics not read by the model; the document page marks them «по тексту». ⏳ Then: rules before the model where a rule is certain.
11. ✅ Anything below confidence thresholds is listed in the web inbox (12a). Splits, pages and assistant edits are settled there, summaries too, persons, dates and characteristics on the document page. ⏳ Then: `list_inbox` / `resolve_inbox` over MCP.
11a. ✅ Essential text (`librarian digest`, `internal/layers`): the verbatim text minus insignificant parts (form notes, ads, contacts, repeated letterheads, barcodes, empty fields), by removal only, checked against the verbatim text (ADR-0005).
11b. ✅ De-identified summary of every document (`librarian digest`; one regeneration on a failed check, then flagged; `librarian show`): no names of patient, doctor or clinic, no identifying numbers; checked by rules (ADR-0005).

Output

12a. ✅ Web interface (ADR-0007) inside `librarian serve`: `/mcp` and `/health` as before, every other path the web (`LIBRARIAN_PUBLIC_URL`; letters over `SMTP_ADDR`, `MAIL_FROM`, optional `SMTP_USER`/`SMTP_PASSWORD`, to the log without `SMTP_ADDR`). «Документы» is a virtual tree whose levels the owner picks (person, year, any characteristic key; «Человек › Год» by default) with chips: the pool above lists the keys not in use, the grouping row below the levels in order; a chip is dragged from the pool into the row, along the row to reorder, back to the pool to drop the level, and the tree reloads at once (`/?by=…`, any number of levels, `/?by=` none); a click without dragging adds the chip to the end of the row or takes it out; a document with several values sits under each, one without a value in the level's «нет …» branch. Documents are listed by a short title (2–6 words: kind and specialty or subject, no date, organisation or names) that the model makes from the de-identified summary after it (`describe`, `texts.title`, also `title` in MCP); the first sentence of the summary stands in until then. The document page shows date and its source, persons, its files (uploaded name, or the folder path), characteristics, batches, open checks, summary, essential and verbatim text, and «Открыть файл» next to each file name: `/doc/<id>/file?n=<i>` serves that file of the original, a PDF at the document's first page (`#page=N`), only while the file still hashes to the original (a folder file changed or gone is refused, the next source is tried); PDF, JPEG, PNG, GIF, WebP and plain text open in the browser, other types only download. «Входящие» (`/inbox`) lists every document that waits for the owner: no person, and every open check of `review` (split, a person other than the batch's, an assistant's edit, a rejected date, summary checks), with counts per kind and a filter by kind. Buttons there and on the document page settle them: «Границы верны» confirms a disputed split for every document of the file (`split.confirmed`), «Принять» / «Отменить» an assistant's refinements (as `doc confirm` / `doc revert`, then reindex); the inbox shows the assistant and the user's words it gave. A new split clears a confirmation. The document page edits whose the document is (persons ticked become the owner's links, the rest are ruled out; nobody ticked means nobody's, and the inbox stops asking) and its date (ДД.ММ.ГГГГ, ММ.ГГГГ, ГГГГ, ДД.ММ without a year; «У документа нет даты»; «Вернуть дату библиотеки»), and its characteristics (add «ключ = значение», «Убрать» rules a value out for good), with an optional reason, as `doc set` does, then reindexes; a new person can be added from the person form (code, name, label, birth date), linked to the document, and the whole account is reindexed so documents naming them are linked too. A flagged summary is accepted («Резюме в порядке», `texts.summary_confirmed`) or made again («Сделать заново», also on any document page: `texts.redo`, the worker remakes essential text, summary, title, characteristics and date; the old ones serve meanwhile); person and date reasons in the inbox link to these forms. The tree remembers per browser tab which branches were open and where it was scrolled (`sessionStorage`), the inbox its scroll; «←» on the document page returns to the tree or the inbox it was opened from. Forms from another origin are refused; cookies HttpOnly, SameSite=Lax, Secure over HTTPS. «Ассистенты» lists connected assistants (name, host, e-mail, last use) and disconnects them. «Загрузить» takes a public cloud link (4) or files (drag and drop, up to 100 MB each, 1 GB a request) with persons (existing or a new one) and characteristics; they are kept in `<account>/files/<sha[:2]>/<sha><ext>`, the name they were sent with in `sources.name`, and make one batch (`kind = upload`); labels are checked before any file is kept. «Пачки» shows each batch's progress (a percent over reading, splitting and search; read, failed, documents, in search; the files not readable, by name) and the worker's state with «Обработать» over the limit. «Папка» browses the account's allowed roots (`librarian account root add|remove|list`; symbolic links resolved, `..` and links out refused) and queues the chosen folder with the same labels; the worker records it as `ingest` does (`pipeline.IngestFolder`, shared with the CLI) and processes it; the files are not copied.
12. ✅ MCP server (`librarian serve`, ADR-0004): `list_persons`, `search_documents`, `get_document`, `update_document` (2d). `search_documents` without words lists every document, newest first, undated last; it returns `total` and `next_offset` for paging (`offset`, `limit` ≤ 50). `missing` names characteristics that may be absent (`date`, `person`): alone it finds documents lacking them, next to a filter on the same characteristic it widens the filter to them. Documents carry `attrs` (key → values) and `batches`; `search_documents` filters by `attrs` (["key=value"], all must hold) and `batch`, and `missing` takes any characteristic key besides `date` and `person`. Documents carry `date`, or `date_partial` when the day or year is unknown, and `get_document` says where the date came from and returns the de-identified summary by default, the essential or verbatim text on request (`layer`). Every document carries `review`: the kinds of open checks (split, creation date, summary), never the text a check caught. With `any_word: true` one word of the query is enough (a user's question put whole: words under four letters and question words are left out, the rarest words rank first, a question of common words only finds nothing); by default every word must occur. `search_documents` with `essential: true` adds the essential text to every document found (for the owner's own assistant, ADR-0009; off by default, principle 9). `add_document` puts an item into the intake: a file (`content` in base64 with `name`, up to 20 MB; the MCP request limit is raised to fit), several files of one message (`files`, 16), a text (`text`, kept as a .txt file) or a public cloud link (`link`, as in 4); exactly one of them, with `reason` (the user's words, required), optional `persons` (existing codes only), `attrs` and `label`. A file is kept like an upload and makes a batch of kind `upload`, a link is queued for the worker and makes a `link` batch; either batch records the assistant (`batches.actor`) and the reason (`batches.reason`, migration 23), shown on «Пачки». Labels on a file already in the library apply at once (`known`). The answer carries `status` (`queued`, `read`, `reading`, `known`, `not_document`) and the batch; without `wait_seconds` and `sieve` (16) the item is read in the background and appears in search within minutes; without background processing a file waits and a link is refused. ⏳ Then: `list_inbox` / `resolve_inbox`, `get_file` (original, for verification), `export_person` / `import_person` (draft names, ADR-0004, ADR-0005).
13. ⏳ Virtual tree over WebDAV (ADR-0008): the account's documents as folders and files with standard names `YYYY-MM-DD <Title>.<ext>` (`docs/filing.md`), built on the fly from the catalog; read access plus one upload folder that feeds the intake. Login by application passwords the owner creates per device in the web (shown once, stored hashed, revocable, files only). Replaces the physical archive tree planned here before.
14. ⏳ Virtual collections: saved catalog queries, available through MCP; whether they appear as folders of the virtual tree is open.
15. ✅ Delete a document in the web (ADR-0008): «Удалить документ» on the document page, `POST /doc/<id>/delete`; the owner's act only, never an MCP tool, and it cannot be undone. The document's texts, date, persons, characteristics, history and search entry go, and its PDF piece. While the original holds other documents it stays (the deleted pages remain inside it, the page says so) and the page range is remembered (`removed_documents`), so a later split does not bring the document back. With the last document the original goes too: its pages, sources and batch links, the library's copy in the store and every piece; its content hash is remembered (`removed_originals`, migration 25), so a folder that still holds the file does not bring it back (intake counts it as skipped, «deleted by the owner»). A file in the owner's folder is never touched. Sending the file again by hand (upload, cloud link, assistant) brings it back as new.
16. ✅ Interactive intake (ADR-0009, `internal/mcpserver/add.go`, `internal/pipeline/read.go`, `internal/sieve`). Several files of one message: `add_document` takes `files` (name and base64 each, 20 MB together); two or more images among them are joined into one PDF in the order sent (`pages.ImagesPDF`: a JPEG is embedded byte for byte, other images as pixels, each page turned by its EXIF orientation), named after the first image, and the splitter cuts it into documents; other files are kept as they are. Waiting: with `wait_seconds` (up to 300) the call holds while the item is read and cut into documents (`pipeline.Worker.Read`: extract and split of these originals only) and answers `status: "read"` with `documents` (`id`, `pages`, the verbatim `text`); the title, summary, date and characteristics are made by the background afterwards, so a new item has no title in the answer. A reading that outlasts the wait answers `reading` and goes on (up to 15 minutes, detached from the call); a file the library already had answers `known`, with its documents when a wait was asked. Sieve: with `sieve: true` (the assistant sends an attachment the user did not ask to save) an item is not kept when its text has under 40 letters and digits, when `openai/gpt-6-luna` judges the text not to be a document (doubt and an unreadable reply keep it), or when its type is not read at all: the original, its pages and its copy in the store are deleted, its hash is remembered (`removed_originals`), an emptied batch is dropped, and the answer says `not_document` with the reason in `not_kept`. Content once deleted by the owner or sifted out is not stored again by a `sieve` call; a call without `sieve` (the user asked to save) keeps everything and brings such content back. Priority: an item an assistant waits for is read at once, beside a running batch, not behind it; the originals being read are claimed and the background run leaves them alone (`pipeline.Tools.Skip`). No correction, un-file or readiness tools.
17. ⏳ Search by meaning (ADR-0009): the essential text cut at paragraph breaks into pieces of about 1500 characters, a vector per piece stored with the model id, a document scores by its best piece, combined with word search; without the embedding service search is by words only. The option of `search_documents` that returns the essential text is built (12).

## Project structure

```
cmd/librarian/   service and CLI entrypoint
docs/filing.md   names, the virtual tree, splitting
docs/adr/        architecture decisions
internal/        application packages (added as the pipeline appears)
deploy/         copies of the files installed on the server
tools/ocrbench/  OCR bake-off and splitting experiment: render pages, run engines, score against hand labels
AGENTS/          agent docs: SPEC, STATE, HISTORY, MEMORY, ENV
```

## Deployment

- A long-running service reachable from the internet over HTTPS: `librarian serve` on the
  owner's Ubuntu server `homesrv` behind Apache at `https://lib.iishu.ru` (systemd unit,
  vhost and certificate hook in `deploy/`). The same server is the dev machine.
- Storage: one directory per account (catalog, files). The catalog
  database is never inside a folder that a sync client rewrites.
- CLI: `librarian account create | email | unbind | root | list`, `login-link`, `token`, `person`, `batch`, `doc`, `index`, `ingest`, `run`, `extract`, `split`, `docs`, `digest`, `date`, `show`, `text`, `dupes`, `stats`, `serve`; data root from `--home` or `LIBRARIAN_HOME`; model stages need `ROUTER_URL`, `ROUTER_TOKEN`; `extract` and cutting need poppler (`LIBRARIAN_POPPLER_DIR` when it is not on PATH). `serve` also runs the pipeline in the background (`LIBRARIAN_AUTO_LIMIT_USD`).

## Current state

- ✅ Repository skeleton, Go module, CLI stub.
- ✅ Measured choices: OCR engine (ADR-0002), splitting method (ADR-0003), text layer model (ADR-0005).
- ✅ First Go slice: account storage, per-account SQLite catalog, folder intake, duplicate and stats reports.
- ✅ Second Go slice: verbatim page text through the text layer or OCR via the router, stored per page in the account catalog; the tesseract second reading with flags it had was removed on 2026-12-05 (ADR-0009).
- ✅ Third Go slice: splitting originals into documents, documents table in the catalog.
- ✅ Fourth Go slice: essential text and de-identified summary per document with checks.
- ✅ Fifth Go slice: persons registry, document dates, full-text index, account tokens, MCP server.
- ✅ Since: batches and characteristics, manual and assistant refinement, creation dates, titles and model characteristics, web interface with e-mail login and OAuth for assistants, uploads, server folders, cloud links, Word and Excel files, background processing in `serve`.
- ✅ Interactive intake for assistants (2026-12-05, ADR-0009): several files in one `add_document`, a wait that returns the reading, the sieve.
- ⏳ Decided 2026-12-05 and not built: WebDAV with application passwords, search by meaning (ADR-0008, ADR-0009).
- ⏳ The other items marked ⏳ in Functional requirements.

See `AGENTS/STATE.md` for the live Now / Next snapshot.

## Data sources & dependencies

- model-router-mcp: `https://mr.wildcar.org/mcp/` over Streamable HTTP, Bearer auth; every call carries
  `external_user_id="librarian:<account_id>"` (per-account spend; the bench tools use plain `librarian`), `app_name="librarian"` and `app_url` = `LIBRARIAN_PUBLIC_URL` (`https://lib.iishu.ru`); without `app_url` the router records the requests as its own site.
- Cloud sources: Yandex Disk, Google Drive, Nextcloud — shared-folder links, read-only.
- ⏳ Embedding service on `homesrv` (`127.0.0.1`, `multilingual-e5-small`), shared with «ИИшечка» (ADR-0009).
- poppler command-line tools (`pdftotext`, `pdftoppm`, and `pdfseparate`, `pdfunite` for cutting): `poppler-utils` on Linux.
- tesseract 5 with the `rus` and `eng` languages: only for `tools/ocrbench`; the service does not need it.
- Old Office files: `catdoc` (.doc) and `python3-xlrd` (.xls); without them such files wait as extraction errors and are retried.
