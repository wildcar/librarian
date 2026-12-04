# Filing («подшивка») — storage, names and the virtual tree

Draft, 2026-10-18; revised 2026-10-19 for the service shape (ADR-0004); rewritten
2026-12-05 after ADR-0008: the library keeps the originals, and the tree people see is
virtual. Contract-level points are mirrored in `AGENTS/SPEC.md`. Parts not built yet are
marked ⏳ there.

Everything below applies **per account**: each account has its own store and catalog, and
nothing is shared between accounts.

## Two layers: the store and the view

**The store** is where the files lie. It is laid out for the application, not for people:

- originals by content hash, `<account>/files/<sha[:2]>/<sha><ext>`, whatever the way in
  (upload, cloud link, assistant, server folder);
- the PDF cut of each document of a multi-document original (see Splitting);
- the catalog (`catalog.sqlite`) with the text layers (ADR-0005) and every fact.

Every original is recorded once by content hash (sha256), together with every place it
was seen (`source_uri`) and the name it came with. The same file sent twice is one
original.

Nobody browses the store. There is no tree of named files on disk and no sidecar files:
the store and the catalog are the only copy and need a backup of their own.

**The view** is what people and programs see: the document tree in the web and the same
tree over WebDAV. Folders and file names are computed from the catalog on the fly, so a
refined date or title changes a name without moving anything, and the owner can regroup
the tree at any time (by year, by any characteristic, by the person a document concerns).

## File names

`YYYY-MM-DD <Title>.<ext>` — e.g. `2026-07-14 Прием кардиолога.pdf`.

- Date is the **creation date** of the document (written, issued, signed), taken from its
  content: never the scan or file date, and never a mark someone wrote on the paper
  afterwards. Scanner timestamps are unreliable: part of the sample set is named
  `Scan_20190101_…`, the scanner's clock was reset.
- Partial date: `2026-07` or `2026`. A document without a date has no date in its name.
- Title is the short title the library gives the document (2–6 words: kind and specialty
  or subject), Russian, sentence case.
- Forbidden on Windows and stripped: `< > : " / \ | ? *`, trailing dots and spaces.
  Collision inside one folder: ` (2)`, ` (3)`.

The person a document concerns is not part of the name: an account is one human's library
(ADR-0008). When the tree is grouped by person, the person is a folder.

## The tree over WebDAV

- Read access to the virtual tree, for any file manager or sync tool.
- One upload folder: a file put there goes into the intake like an upload in the web.
- A document's file is its PDF cut, or the original when the original is one document.
- Login with an application password created in the web per device (shown once,
  revocable, files only).

Open: which groupings appear as top-level folders, names of undated documents in a
date-sorted folder, limits of the upload folder, saved queries (collections) as folders.

## Splitting

A scanned PDF often holds several documents back to back (in the sample folder 32
PDFs hold 68 documents). The librarian splits by page ranges (ADR-0003):

1. Read every page (ADR-0002).
2. One model call per file over the text of all pages returns the first page of each
   document.
3. Text rules check it independently: running page numbers, a repeated letterhead, the
   same case or contract number, a page that starts mid-table, printouts placed before
   their protocol. A strong rule that disagrees with the model
   sends the file to «Входящие».
4. Printouts (ultrasound frames, ECG tapes), specimen sticker sheets and patient
   diaries belong to the protocol of the same examination.
5. Each document's pages are saved as its own PDF. The original stays in the store: when
   the owner corrects the boundaries, the pieces are cut again.

Photos an assistant sends in one message are joined into one PDF in the order sent and
then split like any scan (ADR-0009): the pages of one paper stay together, separate papers
are separated.

Not covered yet: documents whose pages are not contiguous in the scan, and shuffled
page order.

## Accounts and persons

An **account** is one human's library and the unit of isolation (ADR-0004, ADR-0008). Its
documents may concern the owner, another person or nobody; that is an ordinary
characteristic of a document. The account's **persons** are a dictionary of the people
its documents mention: code, full name, aliases (name spellings found in documents), birth
date (tells namesakes apart). The library uses it to recognise a person in the text and to
check that a summary leaks no name. There is no access between accounts.
