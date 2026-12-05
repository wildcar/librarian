package pipeline

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/wildcar/librarian/internal/account"
	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/cut"
	"github.com/wildcar/librarian/internal/extract"
	"github.com/wildcar/librarian/internal/intake"
	"github.com/wildcar/librarian/internal/router"
	"github.com/wildcar/librarian/internal/sieve"
	"github.com/wildcar/librarian/internal/split"
)

// ReadResult is what became of one original an assistant waits for.
type ReadResult struct {
	SHA256 string
	Read   bool   // its page text is in the catalog and it is cut into documents
	Kept   bool   // false: the sieve dropped it, the library holds nothing of it
	Reason string // why it was not read or not kept, for the user
}

// claim marks originals as taken by Read; the returned function frees them.
func (w *Worker) claim(accountID string, shas []string) func() {
	w.init()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.claimed == nil {
		w.claimed = map[string]bool{}
	}
	for _, s := range shas {
		w.claimed[accountID+"/"+s] = true
	}
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, s := range shas {
			delete(w.claimed, accountID+"/"+s)
		}
	}
}

func (w *Worker) isClaimed(accountID, sha string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.claimed[accountID+"/"+sha]
}

// Read reads the given originals at once, apart from the batches (ADR-0009:
// an item an assistant waits for goes first): page text, then, with sieve,
// the judgment whether each is a document at all, then the cut into
// documents. A background run going on at the same time leaves these
// originals alone. The later stages (pieces, summary, date, title, index)
// are the background's: the caller kicks the worker afterwards.
//
// An original the sieve drops is forgotten whole, its file deleted from the
// store. An original that could not be read stays for the background to
// retry.
func (w *Worker) Read(ctx context.Context, accountID string, shas []string, useSieve bool) ([]ReadResult, error) {
	free := w.claim(accountID, shas)
	defer free()
	a, err := account.Open(w.Home, accountID)
	if err != nil {
		return nil, err
	}
	c, err := w.Catalog(a)
	if err != nil {
		return nil, err
	}
	model, closeModel, err := w.Tools.Model(ctx)
	if err != nil {
		return nil, err
	}
	defer closeModel()

	ex := &extract.Stage{Catalog: c, Poppler: w.Tools.Poppler, OCR: model}
	if _, err := ex.Run(ctx, extract.Options{Account: accountID, Workers: max(w.Tools.Workers, 1), Only: shas}); err != nil {
		return nil, err
	}
	out := make([]ReadResult, 0, len(shas))
	var read []string
	for _, sha := range shas {
		r := ReadResult{SHA256: sha, Kept: true}
		status, errText, err := c.ExtractionOf(ctx, sha)
		if err != nil {
			return nil, err
		}
		switch status {
		case catalog.ExtractDone:
		case catalog.ExtractUnsupported:
			r.Reason = "файл этого типа библиотека не читает"
		default:
			r.Reason = "не удалось прочитать, библиотека попробует ещё раз"
			w.log.Printf("%s: read %s: %s", accountID, sha[:12], errText)
		}
		if status == catalog.ExtractDone || (status == catalog.ExtractUnsupported && useSieve) {
			if useSieve {
				why, err := w.sift(ctx, accountID, a, c, model, sha, status == catalog.ExtractDone)
				if err != nil {
					return nil, err
				}
				if why != "" {
					r.Kept, r.Reason = false, why
					out = append(out, r)
					continue
				}
			}
			if status == catalog.ExtractDone {
				read = append(read, sha)
			}
		}
		out = append(out, r)
	}
	if len(read) > 0 {
		sp := &split.Stage{Catalog: c, Model: model}
		if _, err := sp.Run(ctx, split.Options{Account: accountID, Only: read}); err != nil {
			return nil, err
		}
		for i := range out {
			if !out[i].Kept || out[i].Reason != "" {
				continue
			}
			docs, err := c.Documents(ctx, out[i].SHA256)
			if err != nil {
				return nil, err
			}
			if out[i].Read = len(docs) > 0; !out[i].Read {
				out[i].Reason = "не удалось разобрать на документы, библиотека попробует ещё раз"
			}
		}
	}
	return out, nil
}

// sift applies the sieve to one original and, when it is not a document,
// forgets it. It returns why it was dropped, or "" when it stays.
func (w *Worker) sift(ctx context.Context, accountID string, a *account.Account, c *catalog.Catalog, model router.Chatter, sha string, hasText bool) (string, error) {
	why := "файл этого типа библиотека не читает"
	if hasText {
		pages, err := c.Pages(ctx, sha)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		for _, p := range pages {
			b.WriteString(p.Text)
			b.WriteString("\n")
		}
		name := ""
		if files, err := c.SourceFiles(ctx, sha); err == nil && len(files) > 0 {
			name = files[0].Name
		}
		switch {
		case !sieve.Enough(b.String()):
			why = "в файле слишком мало текста, чтобы быть документом"
		default:
			isDoc, _, err := sieve.Judge(ctx, model, accountID, name, b.String())
			if err != nil {
				w.log.Printf("%s: sieve %s: %v (kept)", accountID, sha[:12], err)
			}
			if isDoc {
				return "", nil
			}
			why = "это не похоже на документ"
		}
	}
	kept, err := c.RemoveOriginal(ctx, sha, time.Now())
	if err != nil {
		return "", err
	}
	if err := intake.Discard(a.Root(), kept); err != nil {
		w.log.Printf("%s: sieve %s: %v", accountID, sha[:12], err)
	}
	if err := cut.Remove(a.Root(), catalog.Document{SHA256: sha}, true); err != nil {
		w.log.Printf("%s: sieve %s: %v", accountID, sha[:12], err)
	}
	w.log.Printf("%s: %s not kept by the sieve", accountID, sha[:12])
	return fmt.Sprintf("не подшито: %s", why), nil
}
