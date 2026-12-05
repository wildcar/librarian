# ADR-0008: Own storage of originals, a virtual tree over WebDAV, one account per human

**Status:** Accepted (2026-12-05); built the same day: points 1 (folder files copied), 3 (PDF pieces) and 7 (deletion in the web); WebDAV and application passwords are not built
**Date:** 2026-12-05
**Deciders:** wildcar
**Scope:** storage layout, intake (folders), splitting output, web interface, a new WebDAV endpoint, the data model of persons; amends ADR-0004 (persons, storage), ADR-0005 (the original layer), `docs/filing.md`

---

## Context

Two ideas pulled against each other. A tidy folder tree with unambiguous file names
(`docs/filing.md`) only works when the library holds the files. An outside user already
keeps files somewhere, which argued for a cataloguer that stores no originals: virtual
folders and names, and only the texts and facts kept here.

What the code did by 2026-11-29 was a mix: uploads and files fetched from cloud links were
kept (`files/<sha[:2]>/<sha>`), folder files were only referenced by address and hash, the
named tree of SPEC 13 was never built, and the web tree was already virtual.

The discussion (2026-11-29 to 2026-12-05) settled it:

- A file sent in a chat or uploaded in the web has no other home, and the first consumer,
  the family assistant «ИИшечка», takes documents only as chat attachments.
- Links die (ADR-0007); a hash tells that a file is gone, it does not bring it back.
- The text does not replace the original: handwriting is read at 94%, models have invented
  names and once a diagnosis (ADR-0002), and a better model next year needs the scan.
- Not storing originals adds almost no privacy: the verbatim text of a passport holds what
  the scan holds.
- A physical tree named after facts moves files whenever a date or a title is refined.

## Decision

**1. The library keeps the original of every document.** Whatever the way in (upload,
cloud link, assistant, server folder), the bytes are copied into the account's store. The
store is laid out for the application (content-addressed, as today), not for people.
Originals are still never changed by analysis.

**2. No physical tree of named files.** SPEC 13 and the sidecar tree of `docs/filing.md`
are dropped. Folders and file names are virtual: they are computed from the catalog and
can be regrouped at any time, as the web tree already is.

**3. A PDF that holds several documents is cut physically.** After splitting (ADR-0003)
each document's pages are saved as its own PDF in the store and served as the document's
file. The original stays: when the owner corrects the boundaries, the pieces are cut again.
A file that is one document is not cut and is served as it is.

**4. The virtual tree is served over WebDAV.** Any file manager can mount the account's
library: read access to the tree, plus one folder that takes uploads and feeds the intake.
The names are those of `docs/filing.md` (date, title), built on the fly.

**5. WebDAV logs in with application passwords.** File managers cannot follow a letter or
OAuth; they send a login and a password with every request. The owner creates a password
per device in the web (shown once, stored hashed, revocable, listed like «Ассистенты»). It
opens files only, read and upload, never MCP or the web.

**6. One account per human.** An account is one person's library. It may hold documents
about other people (a parent, a child, a third party) or about nobody: who a document
concerns is an ordinary characteristic of the document, not a level of the data model. The
list of persons stays as a dictionary of names (spellings, birth dates): the library uses
it to recognise people in the text and to check that a summary leaks no name.
Nothing is shared between accounts and there is no delegated access for now.

**7. The owner can delete a document in the web.** With own storage a file sent by mistake
would otherwise stay forever. Deletion is the owner's act in the web interface only, not an
MCP tool. As built: a document that shares its file with others goes alone and the file
stays; the last document takes the original and the library's copy with it; a file in the
owner's folder is never touched and does not come back from that folder.

**8. Photos, when they come, are catalogued by reference.** Their home is the owner's
cloud (unlimited photo storage of Yandex Disk); the library will not copy them. Not
designed yet; recorded so that "where the original lies" stays a property of a file and is
not assumed to be the store.

## Consequences

- Folder intake has to copy files into the store; today it records only the address and
  the hash (SPEC 5). The sample account's folder documents get copied on the next run.
- The store and `catalog.sqlite` become the only copy of the library. The principle "the
  archive can rebuild the catalog" (sidecars) is gone, so a backup is owed. Deferred by the
  owner while the service has few users; an open item in `AGENTS/STATE.md`.
- Cut pieces duplicate the pages of multi-document scans on disk. Accepted: scans are small
  next to the model cost of reading them.
- Holding other people's medical scans brings the duties of a personal-data operator once
  the service has outside users.
- The default grouping of the web tree («Человек › Год») no longer matches the model: an
  account is one human. To be reconsidered when the tree is next touched.
- Documents of a parent or a child live in the account of whoever uploaded them. An
  assistant connected to the parent's own account will not see them. Accepted for now;
  export and import of a person's documents (SPEC 2a) stays the way to move them.
- `get_file` over MCP (ADR-0004 draft) loses most of its reason: files are reachable
  through the web and WebDAV.

## Open questions

- Backup of the store and the catalog.
- WebDAV details: names of undated documents, name collisions, which groupings appear as
  top-level folders, limits of the upload folder.
- Virtual collections (SPEC 14): saved queries as folders of the virtual tree?
- Photos: access to Yandex Disk by the owner's consent (OAuth), what is fetched for
  describing, faces.

## Alternatives considered

- **A pure cataloguer: no originals, only links and hashes** — rejected: chat and web
  uploads have no other home, links die, and the text cannot be verified or re-read
  without the scan.
- **A physical tree with standard names (SPEC 13) as the base** — rejected: every refined
  date or title renames a file, and a tree has one grouping while people want several.
- **Nextcloud mounted over the library's folders** — rejected for now: it needs a physical
  tree, loses share links and tags when files are renamed behind its back (not verified in
  practice), and is a second system to own. WebDAV from the library itself gives file
  access without it; Nextcloud can still mount that WebDAV later.
- **The account token as the WebDAV password** — rejected as the lasting answer: the same
  token opens the whole MCP and would sit in the saved passwords of every device.
- **Persons as a structural level inside an account (ADR-0004)** — replaced: the owner
  wants each human's documents in that human's account and no special machinery for
  "whose document".
