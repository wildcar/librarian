package web

import (
	"errors"
	"net/http"

	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/cut"
	"github.com/wildcar/librarian/internal/intake"
)

// deleteDoc removes a document for good (ADR-0008): the owner's act in the
// web only. The catalog forgets it first; then the library's own files go:
// the document's piece, and with the last document of an original its copy
// in the store. A file in the owner's folder is never touched.
func (s *Server) deleteDoc(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx, id := r.Context(), r.PathValue("id")
	if r.FormValue("sure") != "1" {
		http.Error(w, "удаление не подтверждено", http.StatusBadRequest)
		return
	}
	rm, err := v.Cat.DeleteDocument(ctx, id, s.cfg.Now())
	if errors.Is(err, catalog.ErrNoDocument) {
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "message", map[string]any{"V": v, "Title": "Нет такого документа", "Text": "В вашей библиотеке нет документа " + id + "."})
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	root := v.Acc.Root()
	if err := cut.Remove(root, rm.Document, rm.Whole); err != nil {
		s.log.Printf("delete %s: piece: %v", id, err)
	}
	if err := intake.Discard(root, rm.Kept); err != nil {
		s.log.Printf("delete %s: %v", id, err)
	}
	s.log.Printf("%s: document %s deleted by the owner (original removed: %v)", v.Acc.ID, id, rm.Whole)
	text := "Документ удалён из библиотеки."
	if !rm.Whole {
		text = "Документ удалён. Файл, из которого он вырезан, остаётся в библиотеке: в нём есть другие документы."
	}
	s.render(w, "message", map[string]any{"V": v, "Title": "Документ удалён", "Text": text})
}
