# History

Newest first. Each entry ≤5 lines using the format defined in `AGENTS.md`.

---

## 2026-12-12 · Entry by the account's key: a ticket instead of a second letter
- What: `POST /login/ticket` (account key → one-time address, 60 s, 20 a minute per account) and `GET /login/enter` (session, 303 to `next`); sessions can hold an account without an e-mail (`sessions.account`, `tickets`, registry migration 3); `token create` ends what the old key opened.
- Why: owner, 2026-12-12: a person signed in to «ИИшечка» entered the library again by a letter, and the e-mails of the two drift apart; the contract was fixed there first (`../agentish` `f47c2cb`, its SPEC §4.4).
- Files: internal/users/users.go, internal/web/{web,oauth}.go, internal/web/ticket_test.go, internal/users/users_test.go, cmd/librarian/main.go, AGENTS/SPEC.md, docs/adr/0007-*.md
- My choices, not reviewed: the session holds the account (no 409), a ticket session cannot allow an assistant with a button, a signed-in browser of the same account keeps its session, the header shows «аккаунт <id>».
- Next: the owner walks in from «ИИшечка»; then the web interface on a phone.

## 2026-12-05 · `search_documents` by document ids
- What: `ids` (up to 50) limits a search to the named documents (`catalog.SearchQuery.IDs`).
- Why: owner, 2026-12-05: after a right answer about the last visit, the follow-up «покажи назначения» in «ИИшечка» found other papers and the model took its answer back. «ИИшечка» now remembers the documents of a turn and asks for them again by id.
- Files: internal/catalog/persons.go, internal/mcpserver/server.go, internal/mcpserver/server_test.go, AGENTS/SPEC.md
- Next: the owner updates «ИИшечка» and tries the follow-up again.

## 2026-12-05 · Search finds by title and characteristics, the newest first
- What: the full-text index gets a third column, labels (title and characteristic values, migration 27, weight 4); vectors are headed by the labels; a query merges three lists: words, labels by date, meaning (`catalog.searchAsked`).
- Why: owner, 2026-12-05: «ИИшечка» answered «последний приём гастроэнтеролога» from a bill of 2022; six records with the specialty «гастроэнтеролог», four of 2026, were not found: the word is in their characteristic, not in their text.
- Files: internal/catalog/{catalog,persons,vectors}.go, internal/index/index.go, internal/embed/*, internal/mcpserver/server_test.go, AGENTS/SPEC.md, docs/adr/0009-*.md; in `../agentish`: eight documents a turn instead of three
- Next: the owner asks the question again; tuning on real questions.

## 2026-12-05 · The embedding service is a unit of its own (in the repository of «ИИшечка»)
- What: `../agentish` commit `3bbbfa0`: the model runs in `embed/` as the unit `agentish-embed` on the same port; its worker asks it over HTTP; its deploy installs the unit and stops the worker first.
- Why: owner, 2026-12-05: «Да, вынести» (ADR-0009 point 9); a worker restart no longer takes search by meaning away from the librarian.
- Files: AGENTS/{SPEC,STATE,MEMORY}.md, docs/adr/0009-*.md, deploy/README.md (this repository); the code is in `../agentish`
- Next: the owner updates «ИИшечка» with its button; then tuning the fences on real questions.

## 2026-12-05 · Search by meaning
- What: `internal/embed` (client of the local embedding service, pieces, `Sync`), `doc_vectors` (migration 26), a last pipeline stage `embed` and a catch-up in every worker pass; `search_documents` merges words and meaning by reciprocal rank (`catalog.searchBoth`); `LIBRARIAN_EMBED_URL`.
- Why: owner, 2026-12-05: «давай сделаем поиск по смыслу» (ADR-0009 point 8); «ИИшечка» lost it when its documents moved here.
- Files: internal/embed/*, internal/catalog/{vectors,persons,catalog}.go, internal/pipeline/{pipeline,worker}.go, internal/mcpserver/server.go, cmd/librarian/main.go, AGENTS/SPEC.md, docs/adr/0009-*.md, deploy/README.md
- My choices, not reviewed: summary heads every piece, fences 0.83 / 0.03 set on made-up papers, tie order (ADR-0009 "As built").
- Next: the embedding service as a unit of its own; tuning on real questions.

## 2026-12-05 · «ИИшечка» switched to the library (in its repository)
- What: `../agentish` commit `66438fa`: chat uploads go through `add_document` (photos of a message together, wait, sieve), a turn's documents come from `search_documents` (`any_word`, `essential`), the chip and its «Документы» screen open `lib.iishu.ru`; a token per user; a script carries its old documents.
- Why: owner's choice on 2026-12-05: a token per human, search by words now, a link to the library instead of a screen of its own.
- Files: AGENTS/STATE.md, AGENTS/MEMORY.md, docs/adr/0009-*.md (this repository); the code is in `../agentish`
- Next: the owner turns it on in production (`LIBRARY_URL`, accounts and tokens, `docs-to-library`); then search by meaning.

## 2026-12-05 · Search by any word of a question
- What: `search_documents` takes `any_word: true` (`catalog.SearchQuery.AnyWord`): one word of the query is enough, short and common words are dropped, bm25 puts the rarest first.
- Why: «ИИшечка» is being switched to the library (owner, 2026-12-05) and sends the user's question whole; with every word required a question finds nothing. Search by meaning comes later.
- Files: internal/catalog/persons.go, internal/mcpserver/server.go, AGENTS/SPEC.md
- Next: the switch itself in `../agentish` (a token per user, a link to the library instead of its own documents screen).

## 2026-12-05 · `add_document` waits for the reading, joins photos, sifts non-documents
- What: `files` (images joined into one PDF, `pages.ImagesPDF`, EXIF orientation), `wait_seconds` (answer `read` with the verbatim text; `pipeline.Worker.Read` reads beside a running batch under claims), `sieve` (`internal/sieve`: under 40 letters or judged by GPT-6 Luna, then deleted whole); `search_documents` with `essential: true`.
- Why: ADR-0009 points 1 to 4 and 10. My choices, not reviewed by the owner: wait and sieve are opt-in, no title in the answer, doubt keeps the item, no literal second queue (ADR-0009 "As built").
- Files: internal/mcpserver/{add,server}.go, internal/pipeline/{read,worker,pipeline}.go, internal/sieve/*, internal/pages/{imagepdf,exif,image}.go, internal/catalog/remove.go, internal/intake/store.go, internal/{extract,split}/*.go, AGENTS/SPEC.md, docs/adr/0009-*.md
- Next: the owner reviews those choices; embedding service and search by meaning; real phone photos.

## 2026-12-05 · The owner deletes a document in the web
- What: «Удалить документ» (`POST /doc/<id>/delete`, `catalog.DeleteDocument`, migration 25): a piece of a shared file goes alone and is remembered by its pages; the last document takes the original, the library's copy and the pieces; the content hash is remembered so a folder does not bring it back.
- Why: ADR-0008 point 7. My choice, not discussed with the owner: per-document deletion with the file staying while it has other documents; the deleted pages remain inside that file.
- Files: internal/catalog/{remove,catalog,documents}.go, internal/web/{delete,web}.go, templates/doc.html, internal/intake/intake.go, internal/cut/cut.go, AGENTS/SPEC.md, docs/adr/0008-*.md
- Next: `add_document` that waits for the reading (ADR-0009); copy the sample folder of `sergey` by taking it again.

## 2026-12-05 · Each document of a multi-document PDF gets a PDF of its own
- What: `internal/cut` and `pages.Poppler.Cut` (pdfseparate, pdfunite); pipeline stage `cut` after `split`; `/doc/<id>/file` serves the piece under `YYYY-MM-DD Title.pdf`, cutting on demand; «Открыть документ» on the document page.
- Why: ADR-0008 point 3. Checked on a real 6-page scan: pages 2-3 make a 312 KB piece out of 1.47 MB.
- Files: internal/cut/*, internal/pages/poppler.go, internal/catalog/{documents,texts}.go, internal/pipeline/pipeline.go, internal/web/{original,web,upload}.go, templates/doc.html, AGENTS/SPEC.md
- Next: delete a document in the web.

## 2026-12-05 · Folder files are copied into the store
- What: `intake.Keep` copies each folder file to `files/<sha[:2]>/<sha><ext>` and records it as a source with `kept = 1` (migration 24 marks the old uploads); the copy is read first; a folder taken earlier is copied on its next intake.
- Why: ADR-0008 point 1: the library keeps every original, a folder may move or vanish.
- Files: internal/intake/{store,intake}.go, internal/catalog/{catalog,pages,batches}.go, internal/pipeline/{folder,worker}.go, cmd/librarian/main.go, AGENTS/SPEC.md
- Next: cut PDFs per document; delete a document in the web.

## 2026-12-05 · The tesseract second reading removed
- What: `internal/extract/check.go`, `pages.Tesseract`, `Stage.Verify`, `librarian verify`, `--no-check`, the page flag in `review`, «Прочитано верно» in the web and the catalog calls behind them are gone; a page is read once.
- Why: ADR-0009 point 6, owner's go-ahead: no flag on 156 sample pages, 4 s of CPU a page, false flags expected on phone photos. Old catalogs keep the `check_*`, `flagged`, `pages.confirmed` columns unused (no destructive migration without a backup).
- Files: internal/{extract,catalog,pages,pipeline,report,web,mcpserver}/*, cmd/librarian/main.go, AGENTS/{SPEC,STATE,MEMORY,ENV}.md, AGENTS.md, README.md, docs/adr/000{2,9}-*.md
- Next: store (copy folder files, cut PDFs, delete in the web).

## 2026-12-05 · The service moved to lib.iishu.ru
- What: certificate and Apache vhost for `lib.iishu.ru`, `LIBRARIAN_PUBLIC_URL=https://lib.iishu.ru`, `MAIL_FROM=library@iishu.ru`; the vhost `lib.wildcar.ru` switched off without a redirect, its file and certificate deleted.
- Why: owner's decision; the router project `librarian` already names this site.
- Files: deploy/apache-lib.iishu.ru.conf (renamed), deploy/{README.md,librarian.service}, README.md, AGENTS/{SPEC,STATE,ENV}.md, docs/adr/0007-*.md
- Next: reconnect assistants at the new address; remove the second reading.

## 2026-12-05 · Splitting on Hydrogen; the service gets its own router project
- What: `split.DefaultModel` is `google/gemini-4-hydrogen` with effort `low`; router project `librarian` set up by invitation, its token installed in the service's env file (backup beside it), service restarted.
- Why: owner's decisions. Splitting checked on the 32 sample files over the cached page texts: 31 as Argon, one extra cut (69 documents against 68), $0.21 against $0.39.
- Files: internal/split/split.go, docs/adr/000{2,3}-*.md, AGENTS/{SPEC,STATE,MEMORY,ENV}.md
- Next: move the service to lib.iishu.ru once the DNS record exists; remove the second reading.

## 2026-12-05 · OCR switched to Gemini 4 Hydrogen at low reasoning effort
- What: `extract.DefaultModel` is `google/gemini-4-hydrogen`, every OCR call sends `params.reasoning.effort = "low"` (`router.ChatRequest.Effort`), dry-run estimate $0.015 a page; stored Argon pages are kept; splitting still uses Argon.
- Why: owner's decision after round 3: a fifth cheaper than Argon at the same reading of print; without the effort the model costs three times as much.
- Files: internal/router/{router,app_test}.go, internal/extract/{extract,extract_test}.go, AGENTS/{SPEC,STATE,MEMORY}.md, docs/adr/000{2,9}-*.md
- Next: check the service's router token on the first new scan; remove the second reading.

## 2026-12-05 · OCR round 3: the newer Gemini 4 models are not cheaper
- What: Carbon, Hydrogen, Neon against Argon on the 14 reference pages, at default, low and minimal reasoning effort (`run_router.py --effort`); results in ADR-0002; router project `librarian-dev` set up by invitation. About $5.1 of model spend.
- Why: ADR-0009 asked for cheaper reading. Default reasoning makes the new models 2.5–7× dearer; at low effort Hydrogen saves a fifth, the rest nothing; handwriting varies between runs of one model.
- Files: tools/ocrbench/run_router.py, docs/adr/0002-ocr-engine.md, AGENTS/{MEMORY,STATE,ENV}.md
- Next: phone photos (EXIF, flattening) when the owner supplies them; remove the second reading.

## 2026-12-05 · OCR bench prepared for phone photos
- What: `render.py` takes image files and keeps earlier manifest entries; `run_router.py --photos --exif`; new `compare.py` (numbers one engine has and another lacks, odd lengths, looping, `[?]`) for pages without a reference. No model was run.
- Why: ADR-0009 bench of cheaper models; the run is blocked: dev router token revoked, reference and cache left on the Windows machine, no phone photos yet.
- Files: tools/ocrbench/{render,run_router,compare}.py, tools/ocrbench/README.md, AGENTS/{ENV,STATE}.md
- Next: owner supplies the token, the reference and photos; run carbon, hydrogen, neon against argon.

## 2026-12-05 · Decisions: own storage, virtual tree over WebDAV, interactive intake
- What: ADR-0008 (every original kept, no physical tree, cut PDFs, WebDAV with application passwords, one account per human, deletion in the web) and ADR-0009 (`add_document` waits and returns the reading, sieve in the library, photos joined into a PDF, no second reading, search by meaning, shared embedding service); SPEC, filing.md, AGENTS.md, STATE, MEMORY brought in line. Docs only, no code.
- Why: owner's review of the product shape before connecting «ИИшечка» in place of its own document storage.
- Files: docs/adr/0008-*.md, docs/adr/0009-*.md, docs/adr/000{2,4,5}-*.md, docs/filing.md, AGENTS/{SPEC,STATE,MEMORY}.md, AGENTS.md
- Next: remove the tesseract second reading; bench cheaper OCR models on phone photos.

## 2026-11-28 · Scanner block on port 80 in the Apache site template
- What: `deploy/apache-lib.wildcar.ru.conf` now includes `conf-available/block-exploit-probes.conf` in the port-80 vhost too; the template again matches the file on `homesrv` byte for byte.
- Why: the line was added on the server by hand on 2026-11-28 (the 443 vhost already had it); copying the template over the site file would have dropped it.
- Files: deploy/apache-lib.wildcar.ru.conf
- Next: —

## 2026-10-24 · Grouping chips in the document tree
- What: the three level selects gave way to chips: a pool of keys and a grouping row; drag in, reorder, drag back; the tree reloads at once; a chip is also a link that adds or removes it; no limit of three levels.
- Why: owner asked for drag-and-drop grouping by the documents' characteristics.
- Files: internal/web/{web.go,web_test.go}, internal/web/templates/{tree,parts}.html, AGENTS/SPEC.md
- Next: owner tries it on the phone; `list_inbox` over MCP.

## 2026-10-23 · add_document over MCP; docs brought up to date
- What: MCP `add_document` takes a file (base64, ≤20 MB), a text or a cloud link with persons, characteristics, label and the user's words; batches record the assistant and reason (migration 23, shown on «Пачки»); MCP request limit raised; SPEC, README, STATE, MEMORY brought in line with the code.
- Why: ADR-0004 intake through the assistant; the plan listed done work (model characteristics, persons, MCP skeleton) as next.
- Files: internal/mcpserver/{add,add_test,server}.go, internal/catalog/{batches,catalog}.go, internal/pipeline/folder.go, internal/web/templates/batches.html, cmd/librarian/main.go, AGENTS/*, README.md
- Next: a real assistant saves a document; `list_inbox` over MCP.

## 2026-10-23 · Russian in old Word files
- What: `.doc` text that comes out of catdoc as cp1252 mojibake (no Cyrillic, mostly À–ÿ) is read again with `-s cp1251`; catdoc's «fast-saved» note is dropped; migration 22 re-reads old .doc files and remakes their layers and dates.
- Why: owner's Word 95 file showed «Êàôåäðà ÝÂÌ» in the essential text on the document page.
- Files: internal/pages/{legacy,office_test}.go, internal/catalog/catalog.go
- Next: owner checks the document page; `add_document` over MCP.

## 2026-10-22 · Router calls name lib.wildcar.ru
- What: `chat` calls carry `app_url` from `LIBRARIAN_PUBLIC_URL`; every CLI and worker connection goes through `dialRouter`.
- Why: the router showed librarian's requests under https://mr.wildcar.org, its own address, because no `app_url` was sent.
- Files: internal/router/{router,app_test}.go, cmd/librarian/main.go
- Next: owner checks the router journal.

## 2026-10-22 · Word and Excel files are read
- What: .docx and .xlsx read in Go (tables as «cell | cell», sheets by name, dates from number formats), .doc by catdoc, .xls by python3-xlrd; stored as text pages like plain text, no model, no cost; migration 21 retries files set aside as unsupported.
- Why: owner keeps documents in Word and Excel; they were listed as «не читаются».
- Files: internal/pages/{office,legacy}.go, internal/extract/extract.go, internal/catalog/catalog.go, internal/web/templates/upload.html
- Fixes-on-the-fly: xls2csv shifted dates by four years on a test file, so .xls goes through xlrd.
- Next: try a real .doc; owner's checks of cloud links.

## 2026-10-22 · Public cloud links
- What: `internal/cloud` lists and downloads Yandex Disk, Nextcloud and Google Drive shares (files, folders, Docs as PDF); «Загрузить» takes a link with the same labels; the worker downloads it into the account's store (`pipeline.IngestLink`, batch `kind = link`); «Пачки» shows the queue and download progress.
- Why: ADR-0007 intake — documents kept in clouds, without downloading them by hand.
- Files: internal/cloud/, internal/pipeline/{link,folder,worker}.go, internal/web/{upload,link_test}.go, internal/web/templates/{upload,batches,doc}.html
- Next: try real links of each service; DOCX/XLSX.

## 2026-10-22 · Summary, characteristics and a new person from the page
- What: «Резюме в порядке» / «Сделать заново» (catalog migration 20: `texts.summary_confirmed`, `texts.redo`; the worker remakes the layers, the old ones serve meanwhile); characteristics added and removed on the document page; a new person from the person form, linked here and by name across the account.
- Why: owner wants every inbox reason closed from the web.
- Files: internal/web/{edit,inbox,web}.go, internal/web/templates/{doc,parts}.html, internal/catalog/{texts,persons,catalog}.go
- Next: DOCX/XLSX or cloud links, owner to choose.

## 2026-10-22 · The way back keeps its place
- What: the tree remembers open branches and scroll per tab (`sessionStorage`, branch path by label), the inbox its scroll; «←» on the document page leads to the list it was opened from («Документы» with the same levels, or «Входящие» with its filter).
- Why: owner found «← Документы» always led to a collapsed tree, even from the inbox.
- Files: internal/web/templates/{parts,tree,inbox,doc}.html
- Next: a flagged summary and characteristics from the page.

## 2026-10-22 · Persons and date edited on the document page
- What: «изменить» under «Дата» and «Чей» on the document page: ticked persons become the owner's links, the rest are ruled out (none ticked = nobody's, the inbox stops asking); the date in Russian forms, «нет даты», «вернуть дату библиотеки»; inbox person and date reasons link to the open form.
- Why: owner wants to settle the remaining inbox reasons without the CLI or an assistant.
- Files: internal/web/{edit,inbox,web}.go, internal/web/templates/{doc,parts}.html
- Next: a flagged summary and characteristics from the page.

## 2026-10-22 · Checks settled from the inbox
- What: buttons in «Входящие» and on the document page confirm a disputed split (whole file) or a doubted page, accept or revert an assistant's refinements; catalog migration 19 (`split.confirmed`, `pages.confirmed`, cleared by a new split or reading); «Открыть файл» moved next to each file name.
- Why: owner wants to close checks in one place instead of the CLI; the file button belongs to the file it opens.
- Files: internal/web/{inbox,original,web}.go, internal/web/templates/{doc,inbox,parts}.html, internal/catalog/{persons,pages,documents,catalog}.go
- Next: person, date and summary fixes from the inbox.

## 2026-10-22 · The original on the document page; the inbox
- What: «Открыть файл» serves the original at `/doc/<id>/file` (PDF opens at the document's page; served only while the file hashes to the original; unsafe types only download); «Входящие» (`/inbox`) lists documents without a person and every `review` reason, with counts and a filter by kind.
- Why: owner wants to check a document against its source in one click and see everything waiting for a check on one page instead of per document and in `stats`.
- Files: internal/web/{original,inbox}.go, internal/web/templates/{doc,inbox,parts}.html, internal/catalog/pages.go
- Next: act on inbox items in place (confirm split, page, assistant edit).

## 2026-10-22 · Kind, specialty and organisation read from the text
- What: `titling` became `describe`: one call per document returns the title and `вид`, `специальность`, `организация` (catalog migration 15, `texts.model_attrs`, every document described again); `index` gives them as `source = model` below manual, assistant and batch; the tree can group by them; lists hide model chips, the document page marks them.
- Why: owner wants to find and group documents by kind and specialty, not only by person and year.
- Files: internal/describe/, internal/catalog/{titles,persons,shelf,batches}.go, internal/index/index.go, internal/web/, internal/mcpserver/server.go
- Then: the summary rarely names the author, so the specialty was missing or guessed from referrals; `describe` also reads the essential text (migration 16 describes again) with the summary's leak checks on the title and values.
- Then: owner asked for the specialty to be guessed from the content when not written, marked as a guess (migration 17, `model:guess`, «догадка», MCP `guessed`).
- Next: the original file on the document page; the inbox.
