package mcpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/cloud"
	"github.com/wildcar/librarian/internal/index"
	"github.com/wildcar/librarian/internal/intake"
	"github.com/wildcar/librarian/internal/pages"
	"github.com/wildcar/librarian/internal/pipeline"
)

// MaxAddBytes caps a file sent through add_document: it travels inside one
// JSON request as base64.
const MaxAddBytes = 20 << 20

// Intake is the background worker that takes new files to search and
// downloads cloud links (pipeline.Worker).
type Intake interface {
	Kick()
	IngestLink(accountID, link string, l pipeline.Labels)
	// Read reads originals at once, apart from the batches, for an
	// assistant that waits (pipeline.Worker.Read).
	Read(ctx context.Context, accountID string, shas []string, sieve bool) ([]pipeline.ReadResult, error)
}

// MaxWait caps how long add_document holds the call for the reading.
const MaxWait = 300 * time.Second

// readTimeout bounds a reading nobody waits for any more.
const readTimeout = 15 * time.Minute

// SetIntake lets add_document hand files and links to the worker; without it
// files are kept and wait for the next `librarian run`, links are refused.
func (s *Server) SetIntake(w Intake) { s.intake = w }

type addIn struct {
	Reason  string    `json:"reason" jsonschema:"зачем: что сказал пользователь, его словами"`
	Name    string    `json:"name,omitempty" jsonschema:"имя файла с расширением, например «анализ крови.pdf»; для content и text"`
	Content string    `json:"content,omitempty" jsonschema:"содержимое файла в base64, до 20 МБ"`
	Files   []addFile `json:"files,omitempty" jsonschema:"несколько файлов одного сообщения вместо content: фотографии склеиваются в один PDF в порядке отправки, библиотека сама разделит его на документы; всего до 20 МБ"`
	Text    string    `json:"text,omitempty" jsonschema:"текст документа, если это текст, а не файл"`
	Link    string    `json:"link,omitempty" jsonschema:"публичная ссылка на файл или папку: Яндекс Диск, Nextcloud, Google Drive"`
	Persons []string  `json:"persons,omitempty" jsonschema:"коды людей из list_persons, чьи это документы"`
	Attrs   []string  `json:"attrs,omitempty" jsonschema:"характеристики «ключ=значение» для всех документов из файла или ссылки"`
	Label   string    `json:"label,omitempty" jsonschema:"короткая подпись пачки, например «анализы октябрь»"`
	Wait    int       `json:"wait_seconds,omitempty" jsonschema:"сколько секунд ждать чтения, до 300: тогда в ответе придёт дословный текст документов (documents), по нему можно сразу отвечать пользователю. Без него файл читается в фоне"`
	Sieve   bool      `json:"sieve,omitempty" jsonschema:"true, если пользователь не просил сохранять, а просто прислал вложение: библиотека сама решит, документ ли это, и не-документ не сохранит (not_kept)"`
}

type addFile struct {
	Name    string `json:"name" jsonschema:"имя файла с расширением"`
	Content string `json:"content" jsonschema:"содержимое файла в base64"`
}

// addedDoc is a document cut from what was sent, with its reading.
type addedDoc struct {
	ID    string `json:"id"`
	Pages int    `json:"pages"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text"`
}

// Statuses of add_document's answer.
const (
	addRead    = "read"         // documents carry the text
	addReading = "reading"      // still being read: look by batch later
	addQueued  = "queued"       // taken, read in the background
	addKnown   = "known"        // the library had it already
	addNotKept = "not_document" // nothing was kept
)

type addOut struct {
	Status    string     `json:"status"`
	Batch     int64      `json:"batch,omitempty"`
	Known     bool       `json:"known,omitempty"`
	Queued    bool       `json:"queued,omitempty"`
	Documents []addedDoc `json:"documents,omitempty"`
	NotKept   []string   `json:"not_kept,omitempty"`
	Message   string     `json:"message"`
}

func (t *tools) add(ctx context.Context, req *mcp.CallToolRequest, in addIn) (*mcp.CallToolResult, addOut, error) {
	if strings.TrimSpace(in.Reason) == "" {
		return nil, addOut{}, errors.New("reason обязателен: что сказал пользователь")
	}
	given := 0
	for _, s := range []string{in.Content, in.Text, in.Link} {
		if s != "" {
			given++
		}
	}
	if len(in.Files) > 0 {
		given++
	}
	if given != 1 {
		return nil, addOut{}, errors.New("нужно ровно одно из content, files, text, link")
	}
	l := pipeline.Labels{Persons: in.Persons, Label: strings.TrimSpace(in.Label),
		Actor: assistantOf(req), Reason: strings.TrimSpace(in.Reason)}
	for _, s := range in.Attrs {
		a, err := catalog.ParseAttr(s)
		if err != nil {
			return nil, addOut{}, err
		}
		l.Attrs = append(l.Attrs, a)
	}
	if err := t.knownPersons(ctx, in.Persons); err != nil {
		return nil, addOut{}, err
	}

	if in.Link != "" {
		if _, err := cloud.Parse(in.Link); err != nil {
			return nil, addOut{}, fmt.Errorf("link: %w", err)
		}
		if t.intake == nil {
			return nil, addOut{}, errors.New("фоновая обработка на сервере выключена: ссылку сейчас не принять")
		}
		t.intake.IngestLink(t.acc.ID, in.Link, l)
		return nil, addOut{Status: addQueued, Queued: true, Message: "Ссылка в очереди: библиотека скачает файлы, прочитает их, " +
			"и через несколько минут документы появятся в search_documents."}, nil
	}

	items, err := sentItems(in)
	if err != nil {
		return nil, addOut{}, err
	}
	out := addOut{}
	now := time.Now()
	var stored []intake.Stored
	for _, it := range items {
		// What the owner deleted, or the sieve dropped, an assistant does
		// not bring back on its own; a file the user asked to save does.
		if in.Sieve {
			sum := sha256.Sum256(it.body)
			if gone, err := t.cat.Removed(ctx, hex.EncodeToString(sum[:])); err != nil {
				return nil, addOut{}, err
			} else if gone {
				out.NotKept = append(out.NotKept, it.name+": не подшито: раньше удалено из библиотеки или не было документом")
				continue
			}
		}
		st, err := intake.Store(ctx, t.cat, t.acc.Root(), it.name, bytes.NewReader(it.body), MaxAddBytes)
		if err != nil {
			return nil, addOut{}, err
		}
		stored = append(stored, st)
	}
	if len(stored) == 0 {
		out.Status, out.Message = addNotKept, "Ничего не подшито."
		return nil, out, nil
	}
	var all, fresh []string
	for _, st := range stored {
		all = append(all, st.SHA256)
		if st.New {
			fresh = append(fresh, st.SHA256)
		}
	}
	b := catalog.Batch{Kind: "upload", Label: l.Label, Persons: l.Persons, Attrs: l.Attrs, Actor: l.Actor, Reason: l.Reason}
	if b.ID, err = t.cat.CreateBatch(ctx, b, all, now); err != nil {
		return nil, addOut{}, err
	}
	// A file already in the library gets the labels at once.
	if len(l.Persons) > 0 || len(l.Attrs) > 0 {
		if _, err := index.Run(ctx, t.cat, now); err != nil {
			return nil, addOut{}, err
		}
	}
	out.Batch, out.Known = b.ID, len(fresh) == 0
	batch := fmt.Sprint(b.ID)
	switch {
	case len(fresh) == 0:
		out.Status = addKnown
		out.Message = "Этот файл уже есть в библиотеке; подписи добавлены к его документам (пачка " + batch + ")."
		if in.Wait > 0 {
			if out.Documents, err = t.readings(ctx, all); err != nil {
				return nil, addOut{}, err
			}
		}
	case t.intake == nil:
		out.Status = addQueued
		out.Message = "Файл сохранён (пачка " + batch + "), но фоновая обработка выключена: в поиск он попадёт после обработки владельцем."
	case in.Wait <= 0 && !in.Sieve:
		t.intake.Kick()
		out.Status = addQueued
		out.Message = "Файл принят (пачка " + batch + "): библиотека прочитает его, и через несколько минут " +
			"документы появятся в search_documents с batch=" + batch + "."
	default:
		// Read at once, apart from the batches. The reading does not stop
		// when the call ends: what it leaves, the background finishes.
		done := make(chan []pipeline.ReadResult, 1)
		go func() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
			defer cancel()
			res, err := t.intake.Read(rctx, t.acc.ID, fresh, in.Sieve)
			if err != nil {
				res = nil
			}
			t.cat.DropEmptyBatch(rctx, b.ID) // everything was sifted out
			t.intake.Kick()
			done <- res
		}()
		wait := min(time.Duration(in.Wait)*time.Second, MaxWait)
		var res []pipeline.ReadResult
		finished := false
		if wait > 0 {
			select {
			case res = <-done:
				finished = true
			case <-time.After(wait):
			case <-ctx.Done():
				return nil, addOut{}, ctx.Err()
			}
		}
		if !finished {
			out.Status = addReading
			out.Message = "Файл принят (пачка " + batch + ") и читается: документы появятся в search_documents с batch=" + batch + "."
			if in.Sieve {
				out.Message += " Если это не документ, библиотека его не сохранит."
			}
			break
		}
		var show []string
		names := map[string]string{}
		for _, st := range stored {
			names[st.SHA256] = st.Name
			if !st.New {
				show = append(show, st.SHA256)
			}
		}
		var waiting []string
		for _, r := range res {
			switch {
			case !r.Kept:
				out.NotKept = append(out.NotKept, names[r.SHA256]+": "+r.Reason)
			case r.Read:
				show = append(show, r.SHA256)
			default:
				waiting = append(waiting, names[r.SHA256]+": "+r.Reason)
			}
		}
		if out.Documents, err = t.readings(ctx, show); err != nil {
			return nil, addOut{}, err
		}
		switch {
		case len(out.Documents) > 0:
			out.Status = addRead
			out.Message = fmt.Sprintf("Прочитано и подшито документов: %d (пачка %s). Дословный текст в documents; резюме, дата и название появятся через минуту-две.", len(out.Documents), batch)
		case len(res) > 0 && len(waiting) == 0:
			out.Status, out.Batch = addNotKept, 0
			out.Message = "Ничего не подшито."
		default:
			out.Status = addReading
			out.Message = "Файл принят (пачка " + batch + "), но прочитать его сразу не вышло: библиотека попробует ещё раз в фоне."
		}
		if len(waiting) > 0 {
			out.Message += " " + strings.Join(waiting, "; ") + "."
		}
	}
	out.Queued = out.Status == addQueued || out.Status == addReading
	return nil, out, nil
}

// sent is one file to keep.
type sent struct {
	name string
	body []byte
}

// sentItems turns what add_document was given into the files to keep: the
// text as a .txt file, a file as it is, several files with their images
// joined into one PDF in the order sent (ADR-0009: the photos of one message
// are the pages of one file, which the splitter cuts into documents).
func sentItems(in addIn) ([]sent, error) {
	name := filepath.Base(strings.ReplaceAll(strings.TrimSpace(in.Name), "\\", "/"))
	if in.Text != "" {
		if name == "." || name == "" {
			name = "текст.txt"
		} else if filepath.Ext(name) == "" {
			name += ".txt"
		}
		return []sent{{name, []byte(in.Text)}}, nil
	}
	files := in.Files
	if in.Content != "" {
		files = []addFile{{Name: in.Name, Content: in.Content}}
	}
	var items []sent
	total := 0
	for _, f := range files {
		name := filepath.Base(strings.ReplaceAll(strings.TrimSpace(f.Name), "\\", "/"))
		if name == "." || name == "" {
			return nil, errors.New("name обязателен для каждого файла: по расширению видно, что это за файл")
		}
		if total += base64.StdEncoding.DecodedLen(len(f.Content)); total > MaxAddBytes+3*len(files) {
			return nil, fmt.Errorf("файлы больше %d МБ: пришлите их ссылкой (link)", MaxAddBytes>>20)
		}
		body, err := decode64(f.Content)
		if err != nil {
			return nil, fmt.Errorf("%s: content не base64", name)
		}
		items = append(items, sent{name, body})
	}
	var images [][]byte
	first := -1
	for i, it := range items {
		if pages.ImageTypes[strings.SplitN(http.DetectContentType(it.body), ";", 2)[0]] {
			images = append(images, it.body)
			if first < 0 {
				first = i
			}
		}
	}
	if len(images) < 2 {
		return items, nil
	}
	pdf, err := pages.ImagesPDF(images)
	if err != nil {
		return nil, fmt.Errorf("не удалось собрать фотографии в один файл: %w", err)
	}
	joined := sent{strings.TrimSuffix(items[first].name, filepath.Ext(items[first].name)) + ".pdf", pdf}
	var out []sent
	for i, it := range items {
		switch {
		case i == first:
			out = append(out, joined)
		case pages.ImageTypes[strings.SplitN(http.DetectContentType(it.body), ";", 2)[0]]:
		default:
			out = append(out, it)
		}
	}
	return out, nil
}

// readings returns the documents of the given originals with their verbatim
// text: what the assistant answers the user from (ADR-0009).
func (t *tools) readings(ctx context.Context, shas []string) ([]addedDoc, error) {
	var out []addedDoc
	for _, sha := range shas {
		docs, err := t.cat.Documents(ctx, sha)
		if err != nil {
			return nil, err
		}
		ps, err := t.cat.Pages(ctx, sha)
		if err != nil {
			return nil, err
		}
		for _, d := range docs {
			_, tx, err := t.cat.GetDocument(ctx, d.ID)
			if err != nil {
				return nil, err
			}
			var b strings.Builder
			for _, p := range ps {
				if p.Page >= d.FirstPage && p.Page <= d.LastPage {
					fmt.Fprintf(&b, "--- страница %d ---\n%s\n", p.Page-d.FirstPage+1, p.Text)
				}
			}
			out = append(out, addedDoc{ID: d.ID, Pages: d.LastPage - d.FirstPage + 1, Title: tx.Title, Text: b.String()})
		}
	}
	return out, nil
}

// decode64 takes standard or URL-safe base64, padded or not, with line breaks.
func decode64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	if i := strings.Index(s, ";base64,"); i >= 0 && strings.HasPrefix(s, "data:") {
		s = s[i+len(";base64,"):]
	}
	s = strings.TrimRight(s, "=")
	if strings.ContainsAny(s, "-_") {
		return base64.RawURLEncoding.DecodeString(s)
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func (t *tools) knownPersons(ctx context.Context, codes []string) error {
	if len(codes) == 0 {
		return nil
	}
	ps, err := t.cat.Persons(ctx)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, p := range ps {
		known[p.Code] = true
	}
	for _, c := range codes {
		if !known[c] {
			return fmt.Errorf("человека с кодом %s нет: коды — в list_persons", c)
		}
	}
	return nil
}
