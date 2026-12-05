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
- Decided 2026-12-05, not built yet (ADR-0008, ADR-0009; ⏳ in SPEC): every original kept in the store, no physical tree, cut PDFs per document, virtual tree over WebDAV with application passwords, deletion in the web, person as an ordinary characteristic, `add_document` that waits and returns the reading, sieve in the library, photos of one message joined into a PDF, two queues, search by meaning through a shared local embedding service.
- MCP tools: `list_persons`, `search_documents` (paging, `missing`, `attrs`, `batch`), `get_document` (summary, essential, verbatim), `update_document`, `add_document` (a file in base64, a text or a cloud link; not yet tried by a real assistant).
- Web: login by a letter, document tree grouped by chips, document page with edits and «Открыть файл», «Входящие», «Загрузить» (files, cloud links), «Папка», «Пачки», «Ассистенты».
- Intake: folders, uploads, cloud links, MCP; every original is kept in the account's store (folder files are copied since 2026-12-05; a folder taken before is copied on its next intake, e.g. the sample folder of `sergey` is not copied yet). Formats: PDF, images, plain text, .docx/.xlsx, .doc, .xls.
- Pipeline (the worker in `serve`, or `librarian run`): extract (text layer or Gemini 4 Hydrogen OCR at low reasoning effort, one reading: the tesseract check, `librarian verify`, the page flag and its button in «Входящие» were removed on 2026-12-05; old catalogs keep the unused columns) → split → cut (a PDF of its own for each document of a multi-document PDF, since 2026-12-05; also cut on demand by «Открыть документ») → digest → date → describe → index.
- OCR round 3 done on the 14 reference pages (2026-12-05, ADR-0002): with reasoning effort low Hydrogen is a fifth cheaper than Argon at the same reading of print, Carbon equal, Neon dearer; the owner switched OCR to Hydrogen at low effort (about $0.015 a page; Argon costs $0.019 since its price doubled on 2026-12-01). Splitting moved to Hydrogen too (31 of 32 sample files cut as Argon cuts them, one extra cut). The service has its own router project `librarian` since 2026-12-05 (token in `/etc/librarian/librarian.env`, backup beside it); its first real scan has not been watched yet. The bench cache from Windows is in `~/librarian-bench` (personal data, outside the repo); the hand-made `reference.json` is still missing. Phone photos not tested: none at hand.
- Found on the way: `pages.PrepareImage` ignores EXIF orientation (a phone photo may reach the model sideways) and HEIC is not among the image types read.
- Account `sergey`: the sample folder (68 documents, batch 1 «ЕБВ») plus the owner's uploads; persons ЕБВ (Папа) and ЕСБ (Я).

## Next

Order proposed on 2026-12-05; the model bench and the removal of the second reading are done, the owner has not confirmed the rest:

1. Phone photos through the bench when the owner supplies them: EXIF rotation, flattening (`local/uvdoc`), HEIC.
2. Store: delete a document in the web (copying folder files and cutting PDFs are done).
3. `add_document`: several files into one PDF, wait for the reading, sieve, priority queue; essential text in search results.
4. Embedding service out of the worker of «ИИшечка»; vectors of the essential text; combined search.
5. WebDAV: virtual tree, upload folder, application passwords.
6. Switch «ИИшечка» to the librarian; load its 16 filed documents.

## Open questions

- Backup of the store and the catalog (the only copy now); deferred by the owner.
- `add_document`: what it returns when the reading outlasts the wait; the sieve's threshold, its model call, the fate of rejected bytes.
- How a user of «ИИшечка» maps to an account (a token per user?).
- WebDAV: top-level groupings, undated names, upload limits; collections as folders.
- Default grouping of the web tree now that an account is one human.
- Photos: Yandex Disk by the owner's consent, what is fetched, faces.
- Non-contiguous documents and shuffled pages inside one scan.

## Deferred

- `list_inbox` / `resolve_inbox` over MCP; ODT/ODS, RTF, archives; namesakes (SPEC 9); export / import of a person (SPEC 2a).
- Search ranking: bm25 favours short texts that mention a word; tune on real questions.
- Date sanity: device clocks (an ECG dated 1970), dates before the person's birth.
- `extract` processes originals one after another, pages in parallel.
- No linter beyond `go vet` / `gofmt`; `tools/ocrbench` has no tests (throwaway harness).
- Router provider `codex-oauth` disabled; GPT models via codex subscription not benchmarked.
