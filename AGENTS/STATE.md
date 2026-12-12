# State

Current snapshot. Overwrite this file each iteration. Aim for ≤50 lines: keep pointers and
the live picture here; push detail into `AGENTS/SPEC.md` (the contract) and `AGENTS/HISTORY.md`
(the log).

## Goal

A multi-account librarian service: an account is one human's library (ADR-0008), an
irregular stream of files and links is catalogued, users work with it through an MCP server
from any AI assistant. First real consumer: the family assistant «ИИшечка» (`../agentish`),
whose document storage the librarian replaces (ADR-0009).

## Now

- Live at `https://lib.iishu.ru` on `homesrv` (dev and prod) since 2026-12-05: web interface and MCP at `/mcp`; deployed after every code change (`deploy/README.md`). The old address `lib.wildcar.ru` is switched off without a redirect; assistants connected there must be connected again at the new address. Login letters come from `library@iishu.ru`.
- Decided 2026-12-05, not built yet (ADR-0008, ADR-0009; ⏳ in SPEC): virtual tree over WebDAV with application passwords, person as an ordinary characteristic.
- Search by meaning since 2026-12-05 (SPEC 17): with `LIBRARIAN_EMBED_URL` every document gets vectors (pieces of the essential text headed by the summary, model `multilingual-e5-small` on `127.0.0.1:8091`: the unit `agentish-embed` of «ИИшечка» after its next update by the owner, its worker until then, `../agentish` commit `3bbbfa0`), and `search_documents` merges what words find with what is close in meaning. Checked on made-up papers against the real model; the fences (cosine 0.83, gap 0.03) are not tuned on real questions.
- Search finds by title and characteristics too since 2026-12-05 (the "labels", SPEC 17), and puts the newest documents with matching labels high. Reason: the owner's first real question («последний приём гастроэнтеролога») was answered from 2022, the records of 2026 with the specialty «гастроэнтеролог» were not found. Reproduced and fixed in a test with made-up texts; the owner's account I cannot read. The owner asked again the same day: the answer named the visit of 04.10.2026. His follow-up («покажи назначения») then lost the papers, because «ИИшечка» searched by the follow-up's words alone; it now brings the documents of the turn before by `ids` (`../agentish`, to be deployed by the owner).
- MCP tools: `list_persons`, `search_documents` (paging, `missing`, `attrs`, `batch`, `ids`), `get_document` (summary, essential, verbatim), `update_document`, `add_document` (a file, several files of one message, a text or a cloud link). Since 2026-12-05 (SPEC 16) it can wait for the reading (`wait_seconds`, answer `read` with the verbatim text of each document) and sift non-documents (`sieve`); `search_documents` gives the essential text with `essential: true`. Tried on a throwaway dev account with synthetic pictures (two photos became one PDF and two documents in 7 s; a picture without text and a chat transcript were not kept); not yet used by a real assistant or on real phone photos.
- Entry without a letter since 2026-12-12 (SPEC 1a, ADR-0007 "Entry by the account's key"): «ИИшечка» trades a person's account key for a one-time ticket (`POST /login/ticket`, `GET /login/enter`) and the person lands in the library signed in, on the document asked for. The session holds the account, so no e-mail has to be bound here. Covered by tests; the whole path was walked with curl on a second instance of the deployed binary over throwaway data, the live service was asked only what needs no key (401 for a wrong key, 303 to `/` for a dead ticket). The walk from «ИИшечка» itself («Память» → «Библиотека», the «Подшила документ» chip) is the owner's to try.
- Web: login by a letter or by a ticket, document tree grouped by chips, document page with edits, «Открыть файл», «Открыть документ» (the PDF piece) and «Удалить документ» (since 2026-12-05), «Входящие», «Загрузить» (files, cloud links), «Папка», «Пачки», «Ассистенты».
- Intake: folders, uploads, cloud links, MCP; every original is kept in the account's store (folder files are copied since 2026-12-05; a folder taken before is copied on its next intake, e.g. the sample folder of `sergey` is not copied yet). Formats: PDF, images, plain text, .docx/.xlsx, .doc, .xls.
- Pipeline (the worker in `serve`, or `librarian run`): extract (text layer or Gemini 4 Hydrogen OCR at low reasoning effort, one reading: the tesseract check, `librarian verify`, the page flag and its button in «Входящие» were removed on 2026-12-05; old catalogs keep the unused columns) → split → cut (a PDF of its own for each document of a multi-document PDF, since 2026-12-05; also cut on demand by «Открыть документ») → digest → date → describe → index.
- OCR round 3 done on the 14 reference pages (2026-12-05, ADR-0002): with reasoning effort low Hydrogen is a fifth cheaper than Argon at the same reading of print, Carbon equal, Neon dearer; the owner switched OCR to Hydrogen at low effort (about $0.015 a page; Argon costs $0.019 since its price doubled on 2026-12-01). Splitting moved to Hydrogen too (31 of 32 sample files cut as Argon cuts them, one extra cut). The service has its own router project `librarian` since 2026-12-05 (token in `/etc/librarian/librarian.env`, backup beside it); its first real scan has not been watched yet. The bench cache from Windows is in `~/librarian-bench` (personal data, outside the repo); the hand-made `reference.json` is still missing. Phone photos not tested: none at hand.
- Images are turned by their EXIF orientation since 2026-12-05 (unit-tested, no real phone photo at hand); HEIC is not among the image types read.
- Account `sergey`: the sample folder (68 documents, batch 1 «ЕБВ») plus the owner's uploads; persons ЕБВ (Папа) and ЕСБ (Я).

## Next

Order proposed on 2026-12-05; the model bench, the removal of the second reading, the store (copies, PDF pieces, deletion) and the interactive `add_document` are done; the owner has not confirmed the rest:

0a. The owner tries the entry from «ИИшечка» (2026-12-12): «Память» → «Библиотека» opens the library without asking for the e-mail, the «Подшила документ» chip opens the document itself.
0. The web interface on a phone (owner, 2026-12-05): users of «ИИшечка» open documents from the chat on a phone, and the pages were made for a desktop; look at the document page first.
1. Phone photos through the bench when the owner supplies them: flattening (`local/uvdoc`), HEIC.
2. The owner reviews the choices of ADR-0009 "As built" (opt-in wait and sieve, no title in the answer, doubt keeps the item).
3. The owner updates «ИИшечка» (the embedding service becomes the unit `agentish-embed`; check `systemctl status agentish-embed` and the librarian's search after it). The owner reviews the choices of ADR-0009 "As built" for search by meaning; the fences are tuned on real questions.
4. WebDAV: virtual tree, upload folder, application passwords.
5. «ИИшечка» is switched in code (2026-12-05, `../agentish` commit `66438fa`, its ADR-0007): uploads go through `add_document` with `files`, `wait_seconds` and `sieve`; a turn searches with `any_word` and `essential`; each of its users has an account token, set by the admin there. Live in production since 2026-12-05: the owner set `LIBRARY_URL`, created an account and a token per user, carried the old documents over and checked a real document (the chip appeared, the answer came, the document opened from the library); the leftovers of its own filing are removed there (`bd29c8d`). Account ids stay technical names; making the id equal to the e-mail was weighed and left (owner, 2026-12-05: the id is the data folder, part of the token and the label sent to the router).

## Open questions

- Backup of the store and the catalog (the only copy now); deferred by the owner.
- WebDAV: top-level groupings, undated names, upload limits; collections as folders.
- Default grouping of the web tree now that an account is one human.
- Photos: Yandex Disk by the owner's consent, what is fetched, faces.
- Non-contiguous documents and shuffled pages inside one scan.

## Deferred

- `list_inbox` / `resolve_inbox` over MCP; ODT/ODS, RTF, archives; namesakes (SPEC 9); export / import of a person (SPEC 2a).
- Search ranking: bm25 favours short texts that mention a word; tune on real questions.
- Date sanity: device clocks (an ECG dated 1970), dates before the person's birth.
- `extract` processes originals one after another, pages in parallel.
- The sieve's model call is not counted in any cost report; a file stored a moment before its reading is claimed could be taken by a running batch too (read twice, nothing lost).
- No linter beyond `go vet` / `gofmt`; `tools/ocrbench` has no tests (throwaway harness).
- Router provider `codex-oauth` disabled; GPT models via codex subscription not benchmarked.
