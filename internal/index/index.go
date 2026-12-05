// Package index derives what search needs from the text layers, without model
// calls: the document date, the full-text index and the links to persons.
// It can run any number of times.
package index

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/layers"
)

// Report summarises one run.
type Report struct {
	Documents int
	Dated     int
	Partial   int // a date without a day or a year
	Linked    int // documents with at least one person
	Links     map[string]int
	ByBatch   map[string]int // of the links, given by a batch
}

// Run reindexes every document with text layers.
func Run(ctx context.Context, c *catalog.Catalog, now time.Time) (*Report, error) {
	persons, err := c.Persons(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := c.IndexEntries(ctx)
	if err != nil {
		return nil, err
	}
	rep := &Report{Documents: len(entries), Links: map[string]int{}, ByBatch: map[string]int{}}
	for _, e := range entries {
		if err := one(ctx, c, persons, e, now, rep); err != nil {
			return nil, err
		}
	}
	return rep, nil
}

// Doc reindexes one document, e.g. after a refinement.
func Doc(ctx context.Context, c *catalog.Catalog, docID string, now time.Time) error {
	persons, err := c.Persons(ctx)
	if err != nil {
		return err
	}
	e, err := c.IndexEntryOf(ctx, docID)
	if err != nil {
		return err
	}
	return one(ctx, c, persons, e, now, &Report{Links: map[string]int{}, ByBatch: map[string]int{}})
}

// one derives a document's date, search text, persons and characteristics.
func one(ctx context.Context, c *catalog.Catalog, persons []catalog.Person, e catalog.IndexEntry, now time.Time, rep *Report) error {
	date, partial, source, err := docDate(ctx, c, e, now)
	if err != nil {
		return err
	}
	if err := c.SetDocDate(ctx, e.DocID, date, partial, source); err != nil {
		return err
	}
	if date != "" {
		rep.Dated++
	} else if partial != "" {
		rep.Partial++
	}
	verbatim, err := text(ctx, c, e)
	if err != nil {
		return err
	}
	if err := c.ClearDerived(ctx, e.DocID); err != nil {
		return err
	}
	// What the owner ruled out for this document is never derived again.
	rejected, err := c.DocRejected(ctx, e.DocID)
	if err != nil {
		return err
	}
	codes, fromBatch := map[string]bool{}, map[string]bool{}
	for _, p := range persons {
		if rejected.Persons[p.Code] {
			continue
		}
		if reason := Match(p, verbatim); reason != "" {
			if err := c.LinkPerson(ctx, e.DocID, p.Code, "rule", reason); err != nil {
				return err
			}
			codes[p.Code] = true
		}
	}
	// What the owner said about the batch outranks the rules (ADR-0006):
	// a batch link replaces a rule link to the same person.
	batches, err := c.BatchesOf(ctx, e.SHA256)
	if err != nil {
		return err
	}
	for _, b := range batches {
		for _, code := range b.Persons {
			if rejected.Persons[code] {
				continue
			}
			if err := c.LinkPerson(ctx, e.DocID, code, "batch", fmt.Sprintf("пачка %d", b.BatchID)); err != nil {
				return err
			}
			codes[code], fromBatch[code] = true, true
		}
		for _, a := range b.Attrs {
			if rejected.Rejects(a) {
				continue
			}
			if err := c.SetDocAttr(ctx, e.DocID, a, fmt.Sprintf("batch:%d", b.BatchID)); err != nil {
				return err
			}
		}
	}
	// What the model read from the summary ranks last: a key the owner, an
	// assistant or a batch already gave is left to them.
	given, err := c.DocAttrSources(ctx, e.DocID)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	for _, a := range given {
		taken[a.Key] = true
	}
	for _, a := range e.ModelAttrs {
		if taken[a.Key] || rejected.Rejects(a) {
			continue
		}
		src := catalog.SourceModel
		if e.Guessed[a.Key] {
			src = catalog.SourceModelGuess
		}
		if err := c.SetDocAttr(ctx, e.DocID, a, src); err != nil {
			return err
		}
	}
	// The search text goes last: it holds the characteristics set above.
	labels, err := c.DocLabels(ctx, e.DocID)
	if err != nil {
		return err
	}
	if err := c.IndexText(ctx, e.DocID, e.Summary, e.Essential, labels); err != nil {
		return fmt.Errorf("index %s: %w", e.DocID, err)
	}
	links, err := c.DocLinks(ctx, e.DocID) // manual links count too
	if err != nil {
		return err
	}
	for _, l := range links {
		codes[l.Code] = true
	}
	for code := range codes {
		rep.Links[code]++
	}
	for code := range fromBatch {
		rep.ByBatch[code]++
	}
	if len(codes) > 0 {
		rep.Linked++
	}
	return nil
}

func text(ctx context.Context, c *catalog.Catalog, e catalog.IndexEntry) (string, error) {
	ps, err := c.Pages(ctx, e.SHA256)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, p := range ps {
		if p.Page >= e.FirstPage && p.Page <= e.LastPage {
			b.WriteString(p.Text)
			b.WriteString("\n")
		}
	}
	return b.String(), nil
}

// docDate picks the document date: a refined date first (the owner's or an
// assistant's); then the
// creation date a model read and its
// quote confirmed (internal/dating), with its basis as the source; when the
// model found none, there is none. Until the date stage has run, or when its
// answer was rejected or failed, the summary's first sentence stands in.
func docDate(ctx context.Context, c *catalog.Catalog, e catalog.IndexEntry, now time.Time) (date, partial, source string, err error) {
	if m, origin, ok, err := c.ManualDate(ctx, e.DocID); err != nil || ok {
		if err != nil || m == "" {
			return "", "", "", err
		}
		src := map[string]string{catalog.OriginOwner: "manual", catalog.OriginAssistant: "assistant"}[origin]
		if full, _ := catalog.CheckDate(m); full {
			return m, "", src, nil
		}
		return "", m, src, nil
	}
	d, ok, err := c.GetDocDate(ctx, e.DocID)
	if err != nil {
		return "", "", "", err
	}
	switch {
	case ok && d.Status == catalog.DateDone && len(d.Date) == len("2006-01-02") && d.Date[0] != '-':
		return d.Date, "", "model:" + d.Basis, nil
	case ok && d.Status == catalog.DateDone:
		return "", d.Date, "model:" + d.Basis, nil
	case ok && d.Status == catalog.DateNone:
		return "", "", "", nil
	}
	if s := DateFromSummary(e.Summary, now); s != "" {
		return s, "", "summary", nil
	}
	return "", "", "", nil
}

// DateFromSummary takes the date of the summary's first sentence, which the
// prompt asks to name the document and its date (ADR-0005). No date, or more
// than one different date there, gives "".
func DateFromSummary(summary string, now time.Time) string {
	first := summary
	for i := 0; i+1 < len(summary); i++ {
		if (summary[i] == '.' || summary[i] == '\n') && (i+1 == len(summary) || summary[i+1] == ' ' || summary[i+1] == '\n') {
			// "от 02.04.2022." ends a sentence; "2. апреля" does not occur.
			first = summary[:i]
			break
		}
	}
	ds := layers.Dates(first)
	if len(ds) == 0 {
		return ""
	}
	d := ds[0]
	for _, o := range ds[1:] {
		if o != d {
			return ""
		}
	}
	year := 2000 + d[2]
	if year > now.Year()+1 {
		year -= 100
	}
	t := time.Date(year, time.Month(d[1]), d[0], 0, 0, 0, 0, time.UTC)
	if t.Day() != d[0] || int(t.Month()) != d[1] {
		return "" // 31.02 and the like
	}
	return t.Format("2006-01-02")
}

func norm(s string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(strings.ReplaceAll(s, "ё", "е")) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteRune(' ')
			space = true
		}
	}
	return " " + strings.TrimSpace(b.String()) + " "
}

// Match says why a document belongs to a person, or "" if nothing points to
// them: the full name, a spelling from the aliases, or the birth date.
func Match(p catalog.Person, text string) string {
	t := norm(text)
	if strings.Contains(t, norm(p.FullName)) {
		return "полное имя"
	}
	for _, a := range p.Aliases {
		if n := norm(a); len([]rune(strings.TrimSpace(n))) >= 4 && strings.Contains(t, n) {
			return "вариант имени «" + a + "»"
		}
	}
	if p.BirthDate != "" {
		b, err := time.Parse("2006-01-02", p.BirthDate)
		if err == nil {
			want := [3]int{b.Day(), int(b.Month()), b.Year() % 100}
			for _, d := range layers.Dates(text) {
				if d == want {
					return "дата рождения"
				}
			}
		}
	}
	return ""
}
