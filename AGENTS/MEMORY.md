# Memory

Durable agent memory for this repository: working agreements and facts that are NOT
derivable from the code, git history, or SPEC/STATE/HISTORY.

This is the ONLY agent memory store in the project. Do not use external or per-tool memory
stores — memory must travel with the repo (see AGENTS.md -> Memory). Read at the start of
every session; when you learn something durable, append a short bullet here and commit it
together with the related change.

MEMORY.md = durable facts/agreements; current state -> STATE.md; iteration log -> HISTORY.md.

## Working agreements (feedback)

- Extraction/OCR quality comes first; Python utilities are acceptable when Go or external tools fall short (user, 2026-10-18). Why: the archive is useless if the text is wrong.
- Cloud sources are only read, never written; locally the archive keeps text copies and summaries (user, 2026-10-18). Since 2026-12-05 it keeps the originals of documents too; only photos will stay where they lie (ADR-0008).
- The product is a multi-account service: an account (user) keeps documents of several persons, accounts are isolated, input is an irregular stream, output is an MCP server for any AI assistant (user, 2026-10-19, ADR-0004). Supersedes the 2026-10-18 note that access control was not needed. Since 2026-12-05 an account is one human's library; a document about a parent or a child is an ordinary characteristic, not a special branch (ADR-0008).
- All scanned pages, medical ones included, may be sent to vision models through the router (user, 2026-10-18). Why: reading quality on handwriting matters more than keeping scans local; recorded in ADR-0002.
- Router calls carry `external_user_id="librarian:<account_id>"` in the service (user, 2026-10-19; earlier just `librarian`). Why: spend per account in the router console and `get_usage`; the field does not affect access.
- Connecting an assistant must stay simple: MCP address + account token (user, 2026-10-19); OAuth by a letter added since (ADR-0007), the token still works.
- Persons are never shared between accounts; sharing is export from one account and import into another (user, 2026-10-19). Why: shared ownership is too fragile.
- Originals are only for verification against the primary source; analysis uses the essential text, most requests the de-identified summary without patient, doctor or clinic (user, 2026-10-19, ADR-0005).
- The library is general-purpose: medicine is the first example; tickets, car insurance, contracts, notes and appliance manuals follow (user, 2026-10-21). Why: no domain schemas (lab trends, medication history, referral chains) in the core; the librarian extracts as much as each document gives.
- A document with missing facts stays in circulation with less information; later work only refines (date, person link, outdated facts). Answers state that a document is ambiguous instead of guessing (user, 2026-10-21).
- Characteristics are open, not a fixed column set: tags and per-document characteristics that differ by kind (a photo has a different set from a referral); search must be able to ask for an absent characteristic or treat a filter as optional, rather than special-purpose filters (user, 2026-10-21; tags still an idea).
- The document date is its creation date (a referral written on 12 Sept for 8 Oct is dated 12 Sept) and is the most important date; every dated document must get it. Upload date is secondary, for recalling batches (user, 2026-10-21).
- An assistant may refine documents over MCP, but its changes stay marked as the assistant's until the owner confirms them, and it cannot override the owner's manual facts (user, 2026-10-21).
- A doctor's specialty belongs in the summary: it is not personal data (user, 2026-10-21).
- Talk to the owner in Russian, the end-of-turn recap included; repository docs stay in English (user, 2026-10-23).
- Keep what an assistant can do with a document simple: the owner dropped text corrections from a chat, an un-file button and a readiness flag (user, 2026-12-05). Why: the owner doubts such mechanics would be used; one call that returns the reading is enough (ADR-0009).
- "All models through the router" was never meant for local models: embeddings come from a shared service on `homesrv`, outside the router (user, 2026-12-05).
- Deploy to `homesrv` right after each change is committed (build, install, restart, check `/health`; `deploy/README.md`), without asking (user, 2026-10-22). Why: the owner checks every change live.

## Project facts

- model-router-mcp runs on the owner's old machine (`mr.wildcar.org`), not on `homesrv`: every router call leaves the server, which is why the embedding model is not put behind it (2026-12-05).
- model-router-mcp (Python, separate repo) is the only way to reach AI models; it logs cost by `external_user_id`, so the librarian passes the family member's id there.
- Sample set: 32 scanned medical PDFs from a Brother scanner, 1–15 pages, no text layer at all; part named `Scan_20190101_…` because the scanner clock was reset. Paths: `AGENTS/ENV.md`.
- OCR bake-off 2026-10-18 (ADR-0002): on print all good engines reach 96–99%; handwriting separates them (Gemini Flash Lite 74%, tesseract 9%). Vision models invent plausible wrong surnames from handwriting; tesseract fails visibly.
- Primary OCR model since 2026-12-05 is `google/gemini-4-hydrogen` with reasoning effort `low` (user, after round 3); before that `google/gemini-4-argon`, pinned by `model_id` (user, 2026-10-19). Why: best on handwriting (94%) at ~$0.01/page; the router tiers it `expensive`, so tier-based selection would never pick it.
- OCR round 2 (2026-10-19): Gemini 4 Argon best (99%, handwriting 94%). Claude Haiku 5.5 scores 96% but invented a malignant diagnosis on a handwritten note — aggregate scores hide dangerous hallucinations. DeepSeek v4.1 Flash loops to the 131k output limit; Mistral Small 4 hits provider 429 even with 20 s pauses.
- OCR round 3 (2026-12-05, ADR-0002): Gemini 4 Carbon, Hydrogen and Neon reason before answering and bill it as output: 2.5–7× Argon per page unless the call sends `params.reasoning.effort = "low"` (it cannot be switched off). At low effort Hydrogen is about a fifth cheaper than Argon, Carbon equal, Neon dearer; quality on print is the same. Argon doubled in price on 2026-12-01: about $0.019 a page.
- OpenRouter's price-sorted routing (`:floor`, the same as `params.provider.sort = "price"`) passes through the router's `chat` without an error, but the router computes cost itself from catalog prices (`cost_source: computed`), so a saving cannot be seen from here; it is a setting for the router, judged in OpenRouter's own billing (2026-12-05).
- Handwriting differs between two runs of the same model (a year read as 1949, then 1999 by Argon): a difference of a few numbers between models on a small set is noise, not a ranking.
- New router models stay unconfirmed until their first successful request; a registry prune removes unconfirmed rows (owner, 2026-10-19).
- Handwritten dates on the first page of documents (58 of 68 in the sample) were the owner's own marks for that batch only (user, 2026-10-19). Why it matters: do not use them as a signal; document dates come from the content. Without them, splitting rules drop to 75% recall while the whole-file Argon call stays at 100%.
- Splitting multi-document scans: one whole-file chat call (Gemini 4 Argon until 2026-12-05, then Gemini 4 Hydrogen at low effort by the owner's decision: 31 of 32 sample files cut the same, one extra cut), text rules as a cross-check; `decide` is not used for splitting (user, 2026-10-19, ADR-0003). Why: 100% on 27 files against 94% for rules and 78% for decide.
- Essential text and summaries: `openai/gpt-6-luna` (user, 2026-10-19, ADR-0005). The layers are not folded into the OCR call: OCR is per page and precedes splitting, and the verbatim layer must stay a pure reading.
- Text layers (2026-10-19): a model told to drop repeated headers drops every copy, and a running header may be the only place the patient's name is — always restore the first copy. Claude Haiku 5.5 leaked a clinic as an acronym and (earlier) invented a diagnosis; Gemini 3.1 Flash Lite invented a date — neither suits medical text.
- Go pipeline OCR (pdftoppm grayscale, long side 2000, same prompt) matches the Python bench: 98% vs 99% facts, $1.39 for 156 pages (2026-10-19).
- Gemini 4 Argon sometimes corrects typos of the original despite the prompt (seen once in 156 pages, 2026-10-20); the tesseract second reading surfaced such cases as missing words; it left the pipeline on 2026-12-05 (ADR-0009), so a corrected typo or a dropped line on print now goes unnoticed.
- Second-reading thresholds were set on the sample (min real share 0.92, max missing run 1); revisit them on the first batch from another clinic.
- Without the owner's handwritten dates, "same letterhead" and "same contract number" are wrong as strong split signals (2026-10-20): one clinic's form or contract carries many separate documents. Recalibrate rules with `TestCalibrateRules` on new batches.
- GPT-6 Luna summaries sometimes compute new numbers (two 14-day courses → «28 дней»); the number check flags them, which is intended (2026-10-20).
- Date parsing for checks must handle: abbreviated/upper-case months, Roman months with Cyrillic Х, month-first «ДЕК 4, 2019», no swallowing on rejected candidates, sizes «5 × 9,12», times before dates (tests in internal/layers).
- MCP tokens are `lib_<account>_<secret>`; the secret is base64url and may contain `_`, so split on the first `_` after the prefix (a flaky-test lesson, 2026-10-20).
- Slashed dates like «09/06/2026» on device printouts are day first here; GPT-6 Luna read one as 6 September, and only the quote check caught it (2026-10-21).
- A date at the end of a record or next to the signature is the document's date, even when the form's printed date field is empty (owner, 2026-10-21, on two consultation forms where OCR shows the signature as «[?]»).
- Creation date on the sample (2026-10-21): 64 of 68 confirmed by quote, 2 without a creation date (an appointment memo, undated recommendations), 2 rejected (a slashed date, an OCR-garbled «2«5» / X 2019»); $0.008 per run.
- FTS5 in modernc sqlite: use the table name, not an alias, in MATCH and bm25().
- Router `decide` replies carry cost in `cost_usd` (not `cost`).
- Router provider `codex-oauth` was disabled on 2026-10-18; OpenAI models were reached through OpenRouter instead.
- Router tools useful here: `chat` (text and images), `decide` (typed yes/no, choice, score questions with probabilities), `local/uvdoc` (unwarps photographed pages).
- «ИИшечка» (`../agentish`, `lib/library-client.ts`) calls `/mcp` with one POST per tool call and no `initialize`: it relies on `Stateless: true` of the streamable handler and on account tokens (`Bearer lib_…`). Changing either breaks its documents (2026-12-05).
- Embeddings (2026-12-05): `multilingual-e5-small` gives cosines of 0.75–0.89 for anything in Russian, so only a narrow band tells relevant from not (fence 0.83 in `internal/catalog/vectors.go`). A short general passage (a one-sentence summary) scores high against any short question; never embed it alone. A 1200-character piece takes about 0.2 s on `homesrv`, a question 7 ms.
- «ИИшечка» (`../agentish`, `lib/library-client.ts` `loginTicket`, its SPEC §4.4) walks its users into the web by `POST http://127.0.0.1:8090/login/ticket` with the account key and reads only `url` from the answer, which must lead to its `LIBRARY_WEB_URL`; any answer but 200 means "no ticket" to it. The contract (SPEC 1a here) changes only together with that repository (owner, 2026-12-12).
- The embedding service on `127.0.0.1:8091` is the unit `agentish-embed` of «ИИшечка» (`../agentish/embed/`, a process of its own since its commit `3bbbfa0`; inside its worker before); its contract (`POST /embed {text, kind}`, `GET /health`) is used by the librarian too since 2026-12-05. Changing it there breaks search by meaning here.
