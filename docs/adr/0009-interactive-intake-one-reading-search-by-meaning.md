# ADR-0009: Interactive intake for assistants, one reading, search by meaning

**Status:** Accepted (2026-12-05); built the same day: points 1 to 4 (interactive `add_document`, see "As built"), point 6 (one reading), the model bench of point 7 on scans, and the search option of point 10, search by meaning (8), the embedding service as a unit of its own (9, `agentish-embed`, in force after the next update of «ИИшечка»); «ИИшечка» is switched (`../agentish` ADR-0007), live in production since 2026-12-05
**Date:** 2026-12-05
**Deciders:** wildcar
**Scope:** MCP `add_document`, the worker queue, extraction (ADR-0002), search, a shared embedding service on `homesrv`; the document subsystem of the neighbouring repository `agentish` («ИИшечка»)

---

## Context

The family assistant «ИИшечка» (`../agentish`) keeps documents itself: a chat attachment is
read by the chat's vision model, a model decides whether it is a document, the original
goes to `docs/ГГГГ/ММ/`, the text to a companion file, and memory retrieval finds it by
words and by meaning (vectors of `multilingual-e5-small`, served by its worker on
`127.0.0.1:8091`). About 1.2–1.5 thousand lines; 16 filed documents and no user
corrections on 2026-12-05.

The owner wants the librarian to replace that storage. The two pipelines differ:

- The librarian reads better (a measured OCR model, splitting, a creation date confirmed by
  a quote) but answers in minutes; a chat needs the text in the same turn, because the
  document comes with a question.
- «ИИшечка» has things the librarian lacks: a sieve (is this a document at all), search by
  meaning, flattening of photographed pages, text corrections from the chat.
- Several photos of one paper are the usual chat case; the librarian splits a file into
  documents but never joins files.

The second reading by tesseract (ADR-0002) was weighed again. On the 156 sample pages it
raised no flag and found one silently corrected typo; it catches a dropped line on about
half of the pages and never a wrong digit or handwriting; it costs about 4 s of CPU per
page and once starved the server for an hour; phone photos would make it flag falsely.

## Decision

**1. One call, one reading.** `add_document` can wait for the reading and return it: whether
the item was filed, the verbatim text, the title. The assistant answers the user's question
from that text; the rest of the pipeline (essential text, summary, date, characteristics,
index) runs in the background. «ИИшечка» drops its own recognition: the text a user was
answered from and the text in the library are the same reading.

**2. The sieve lives in the library.** An item whose text is under a threshold, or that a
model judges not to be a document, is not kept, and the answer says so. The assistant sends
every attachment and does not decide itself.

**3. Photos sent together become one PDF.** `add_document` takes several files of one
message; the library joins the images into one PDF in the order sent and its splitter
(ADR-0003) cuts it into documents. A discharge on three photos stays one document; three
separate papers are still separated. No detection of "is this the same paper" is built.

**4. Two queues.** Items an assistant waits for are read before batches (folders, cloud
links). «ИИшечка» limits how much a chat message may carry; more than that is sent as a
batch and answered when it is ready.

**5. No correction, "do not file" or readiness mechanics in MCP.** Text corrections from a
chat, an un-file button and a readiness flag are neither added to MCP nor kept in
«ИИшечка»: the owner doubts they would be used. A wrong reading is remade in the web
(«Сделать заново»), a wrong document is deleted there (ADR-0008).

**6. Reading is one model, without the second reading.** Pages are read by one vision
model only (`google/gemini-4-argon` when this was written; `google/gemini-4-hydrogen` at
low reasoning effort since the bench of point 7, ADR-0002 round 3). The tesseract check leaves the pipeline, the catalog flags
and «Входящие»; it stays in `tools/ocrbench` as an instrument for comparing models.

**7. A bench before changing the model.** The cheaper new models (neon, hydrogen) are
measured in `tools/ocrbench` on a set widened with phone photos and handwriting, judged by
the kind of errors, not only the score (ADR-0002: 96% with an invented diagnosis). The same
run decides whether photographed pages need flattening (`local/uvdoc`); until then the
librarian does not flatten.

**8. Search by meaning.** The essential text of a document is cut at paragraph breaks into
pieces of about 1500 characters, each piece gets a vector, and a document scores by its
best piece; word search and vectors are combined. Vectors are stored with the model's id
so the model can be changed. At the expected sizes a plain scan in memory is enough.

**9. One shared embedding service on this machine.** The HTTP service that «ИИшечка» has
inside its worker (`worker/embed-server.ts`: `POST /embed`, query and passage roles of e5,
the model's name in the answer) moves out into a service of its own on `127.0.0.1`, used
by both applications. When it is down, both search by words only. This is an exception to
"all model calls go through model-router-mcp": the router lives on another machine, the
model is local, and the rule was never meant to cover it (owner, 2026-12-05).

**10. What «ИИшечка» gets.** Its own assistant asks for the essential text, not the
de-identified summary. Library results and memory results go to the model as two separate
blocks; no common ranking is built. The 16 filed documents are loaded into the library as
ordinary uploads.

## Consequences

- The librarian needs: several files in one `add_document`, a wait with a time limit, a
  sieve stage with a "not a document" verdict, a priority lane in the worker, a search
  option that returns the essential text.
- «ИИшечка» loses about 1.2–1.5 thousand lines of document code, its `docs/` folders, and
  the flattening step; its chat keeps one call and a limit on attachments.
- Every chat image costs a reading (about $0.01 a page) even when it turns out not to be a
  document. «ИИшечка» pays the same today.
- Without the second reading a dropped line on a printed page goes unnoticed. Accepted on
  the measured record (no flags on the sample); the bench keeps the instrument.
- Diaries of «ИИшечка» stay in its memory; they are not filed as documents.
- The two applications now share a service and the librarian becomes a dependency of the
  chat: when it is down, «ИИшечка» must still answer (from the picture) and retry the
  filing later.
- The essential text holds names and numbers; it is embedded by a local model, so nothing
  new leaves the machine.

## As built (2026-12-05)

Choices made while building points 1 to 4; the owner has not reviewed them yet.

- Waiting and the sieve are asked for by the caller (`wait_seconds` up to 300, `sieve`); an
  `add_document` without them works as before. An assistant that files what the user asked
  to save sends no `sieve`; one that passes every attachment sends it.
- A reading that outlasts the wait answers `status: "reading"` with the batch number; the
  reading goes on, detached from the call, and the documents are found by the batch.
- The answer has the verbatim text of every document, not the title: titles are made by a
  later stage and would add a model call to the wait. This departs from point 1.
- The sieve: under 40 letters and digits is not a document (the threshold of «ИИшечка»);
  otherwise `openai/gpt-6-luna` judges the text, and doubt or an unreadable reply keeps the
  item (the owner can delete a kept item, a dropped one is lost). A rejected item is deleted
  whole, bytes included, and its hash is remembered, so the same attachment sent again with
  `sieve` is not read a second time. Sent without `sieve` it is kept.
- "Two queues" is built as reading at once beside a running batch: the originals an
  assistant waits for are claimed and the background run skips them. There is no second
  queue to drain.
- Photos are joined only inside one call; a JPEG goes into the PDF byte for byte, the page
  is turned by the EXIF orientation.

Choices made while building point 8, the same day; not reviewed by the owner either.

- A piece is up to 800 characters of the essential text headed by the summary (up to 400),
  not 1500 of the text alone. The model reads about 500 tokens, and «ИИшечка» settled on
  1200 characters for the same model. The summary as a piece of its own was tried and
  dropped: a short general sentence came close to any short question («расскажи анекдот»
  found an echocardiography protocol).
- A document counts as found by meaning when its closest piece has a cosine of at least
  0.83 and is within 0.03 of the best document; at most 10 are added. The numbers are for
  `multilingual-e5-small` on six made-up papers and nineteen questions
  (`internal/embed/live_test.go`), not on real ones.
- Words and meaning are merged by reciprocal rank. On equal places meaning goes first for
  a whole question (`any_word`), words first for exact words.
- The first real question failed («когда был последний приём гастроэнтеролога», owner,
  2026-12-05): the answer came from a bill of 2022, the records of 2026 were not found. Their
  texts never say «гастроэнтеролог», it is their characteristic, and neither the word index
  nor the vectors held characteristics or titles. Since then both do (the "labels"), and a
  third list joins the merge: documents whose labels hold the words of the query, the
  newest first. «ИИшечка» takes eight documents for a turn instead of three.
- Vectors are made by the last stage of a run and by every pass of the worker for an idle
  account; the service being down is not an error of a run.
- Point 9: the service is a process and a systemd unit of its own, `agentish-embed`, on the
  same `127.0.0.1:8091`. Its code stays in the repository of «ИИшечка» (`../agentish/embed/`,
  commit `3bbbfa0`) and is installed by its deploy: the model runs on Node there, and a
  third repository for eighty lines was not worth it. The librarian calls it at
  `LIBRARIAN_EMBED_URL`. The request and the answer are a contract between the two
  repositories.

## Open questions

- Resolved 2026-12-05: a user of «ИИшечка» maps to an account by an account token the admin sets there (one account per human, ADR-0008).
- Results of the bench: the model, flattening.

## Alternatives considered

- **«ИИшечка» reads with the same Gemini model itself and the library reads again** —
  rejected: two paid readings, and the two texts are close but not equal.
- **The chat model answers from the picture while the library reads separately** —
  rejected: an answer in the chat and the library can silently disagree on a dose or a
  date. It remains the fallback when the library is down.
- **The embedding model behind the router** — rejected: the router is on another machine,
  so every chat turn would fetch its query vector over the internet.
- **Each application with its own embedding model** — rejected: about half a gigabyte of
  RAM twice on a 7.6 GB server, and Go would need a C library or a side process anyway.
- **The librarian calling the worker of «ИИшечка» directly** — rejected: the library must
  not depend on an application that uses it.
- **Keeping the second reading in the pipeline** — rejected, see Context.
- **Filing chat diaries as documents to have one search** — rejected: the rest of the
  memory stays in «ИИшечка», so two lists remain, and every diary would cost model calls.
