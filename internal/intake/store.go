package intake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wildcar/librarian/internal/catalog"
)

// Stored is a file kept in the account's store.
type Stored struct {
	Name   string
	SHA256 string
	New    bool // the original was new to the account
	Size   int64
}

// Store keeps an uploaded file in the account's own store, <root>/files,
// since it has no other source (ADR-0004), and records it as the library's copy.
// The file is named by its content, so the same upload twice is one file.
func Store(ctx context.Context, cat *catalog.Catalog, root, name string, r io.Reader, maxBytes int64) (Stored, error) {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if reason := skipReason(name); reason != "" {
		return Stored{}, fmt.Errorf("%s: %s", name, reason)
	}
	dir := filepath.Join(root, "files")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Stored{}, err
	}
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return Stored{}, err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, maxBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Stored{}, fmt.Errorf("%s: %w", name, err)
	}
	if n > maxBytes {
		return Stored{}, fmt.Errorf("%s: больше %d МБ", name, maxBytes>>20)
	}
	if n == 0 {
		return Stored{}, fmt.Errorf("%s: пустой файл", name)
	}
	sha := hex.EncodeToString(h.Sum(nil))
	final, err := place(dir, tmp.Name(), sha, name)
	if err != nil {
		return Stored{}, err
	}
	mime, err := ContentMIME(final)
	if err != nil {
		return Stored{}, err
	}
	st, err := os.Stat(final)
	if err != nil {
		return Stored{}, err
	}
	isNew, err := cat.RecordSeen(ctx, catalog.Seen{URI: URI(final), SHA256: sha, Size: n, MTime: st.ModTime(),
		MIME: mime, ExtMIME: ExtMIME(name), Name: name, Kept: true, At: time.Now()})
	if err != nil {
		return Stored{}, err
	}
	return Stored{Name: name, SHA256: sha, New: isNew, Size: n}, nil
}

// Discard deletes the library's own copies of an original the catalog has
// forgotten (file:// URIs from catalog.DeleteDocument or RemoveOriginal).
// Only files inside the account's store go: a path anywhere else is left
// alone and named in the error.
func Discard(root string, kept []string) error {
	store := filepath.Join(root, "files") + string(filepath.Separator)
	var errs []error
	for _, uri := range kept {
		p, err := PathFromURI(uri)
		if err == nil && !strings.HasPrefix(filepath.Clean(p), store) {
			err = fmt.Errorf("%s is outside the store, left alone", p)
		}
		if err == nil {
			if err = os.Remove(p); os.IsNotExist(err) {
				err = nil
			}
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// place moves a finished temporary file to its place in the store,
// <dir>/<sha[:2]>/<sha><ext>, the extension taken from the name it came with.
func place(dir, tmp, sha, name string) (string, error) {
	ext := strings.ToLower(filepath.Ext(name))
	if len(ext) > 10 || strings.ContainsAny(ext, " /") {
		ext = ""
	}
	sub := filepath.Join(dir, sha[:2])
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return "", err
	}
	final := filepath.Join(sub, sha+ext)
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	return final, nil
}

// Keep copies a folder file into the account's store, <root>/files, unless
// the store has that original already (ADR-0008: the library keeps every
// original; a folder may move or vanish). The folder file is only read. It
// reports whether a copy was made.
func Keep(ctx context.Context, cat *catalog.Catalog, root, path, sha, mime string) (bool, error) {
	if uri, err := cat.KeptCopy(ctx, sha); err != nil {
		return false, err
	} else if uri != "" {
		if p, err := PathFromURI(uri); err == nil {
			if _, err := os.Stat(p); err == nil {
				return false, nil
			}
		}
	}
	dir := filepath.Join(root, "files")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	src, err := os.Open(path) // read-only: originals are never modified
	if err != nil {
		return false, err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(dir, ".copy-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), src)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, fmt.Errorf("copy %s: %w", path, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != sha {
		return false, fmt.Errorf("copy %s: the file changed while it was read", path)
	}
	name := filepath.Base(path)
	final, err := place(dir, tmp.Name(), sha, name)
	if err != nil {
		return false, err
	}
	st, err := os.Stat(final)
	if err != nil {
		return false, err
	}
	// No extension type: the folder source already carries it, and one
	// mismatch should be reported once.
	_, err = cat.RecordSeen(ctx, catalog.Seen{URI: URI(final), SHA256: sha, Size: n, MTime: st.ModTime(),
		MIME: mime, Name: name, Kept: true, At: time.Now()})
	return err == nil, err
}
