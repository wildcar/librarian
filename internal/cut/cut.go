// Package cut saves each document of a multi-document PDF as a PDF of its
// own in the account's store (ADR-0008): the file a person or a file manager
// gets for the document. The original stays in the store, so when the
// boundaries change the pieces are cut again. A file that is one document is
// not cut.
package cut

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/intake"
	"github.com/wildcar/librarian/internal/pages"
)

// dir is where the pieces of one original lie.
func dir(root, sha string) string {
	return filepath.Join(root, "cuts", sha[:2], sha)
}

// Path is where the piece of a document lies: named by its page range, so a
// new split never serves a piece of the old one.
func Path(root string, d catalog.Document) string {
	return filepath.Join(dir(root, d.SHA256), fmt.Sprintf("%d-%d.pdf", d.FirstPage, d.LastPage))
}

// Ensure returns the piece of a document, cutting it out of src (the
// original PDF) when it is not there yet.
func Ensure(ctx context.Context, pop pages.Poppler, root string, d catalog.Document, src string) (string, error) {
	out := Path(root, d)
	if st, err := os.Stat(out); err == nil && st.Size() > 0 {
		return out, nil
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return "", err
	}
	if err := pop.Cut(ctx, src, out, d.FirstPage, d.LastPage); err != nil {
		return "", err
	}
	return out, nil
}

// Remove deletes the piece of a deleted document, or, when the original went
// too, every piece of it.
func Remove(root string, d catalog.Document, whole bool) error {
	if whole {
		return os.RemoveAll(dir(root, d.SHA256))
	}
	if err := os.Remove(Path(root, d)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Source finds a present file of an original whose content still is the
// original's; the library's own copy comes first.
func Source(ctx context.Context, c *catalog.Catalog, sha string) (string, error) {
	files, err := c.SourceFiles(ctx, sha)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if f.Missing {
			continue
		}
		if got, err := intake.HashFile(f.File); err == nil && got == sha {
			return f.File, nil
		}
	}
	return "", fmt.Errorf("%s: no file of the original is in place", sha[:12])
}

// Report summarises one run.
type Report struct {
	Made    int // pieces cut in this run
	Removed int // pieces of an older split removed
	Errors  []string
}

// Run cuts every piece that is missing and removes the pieces no document
// has any more.
func Run(ctx context.Context, c *catalog.Catalog, pop pages.Poppler, root string) (*Report, error) {
	docs, err := c.CutDocuments(ctx)
	if err != nil {
		return nil, err
	}
	rep := &Report{}
	want := map[string]map[string]bool{} // original -> its pieces' paths
	src := map[string]string{}
	for _, d := range docs {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		if want[d.SHA256] == nil {
			want[d.SHA256] = map[string]bool{}
		}
		out := Path(root, d)
		want[d.SHA256][out] = true
		if st, err := os.Stat(out); err == nil && st.Size() > 0 {
			continue
		}
		s, ok := src[d.SHA256]
		if !ok {
			if s, err = Source(ctx, c, d.SHA256); err != nil {
				rep.Errors = append(rep.Errors, err.Error())
			}
			src[d.SHA256] = s
		}
		if s == "" {
			continue
		}
		if _, err := Ensure(ctx, pop, root, d, s); err != nil {
			rep.Errors = append(rep.Errors, fmt.Sprintf("%s: %v", d.ID, err))
			continue
		}
		rep.Made++
	}
	// Pieces of a split that no longer holds.
	olds, _ := filepath.Glob(filepath.Join(root, "cuts", "*", "*"))
	for _, od := range olds {
		keep := want[filepath.Base(od)]
		files, _ := filepath.Glob(filepath.Join(od, "*"))
		for _, f := range files {
			if !keep[f] && os.Remove(f) == nil {
				rep.Removed++
			}
		}
		if len(keep) == 0 {
			os.Remove(od)
		}
	}
	return rep, nil
}
