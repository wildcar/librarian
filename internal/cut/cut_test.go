package cut_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/cut"
	"github.com/wildcar/librarian/internal/intake"
	"github.com/wildcar/librarian/internal/pages"
)

// makePDF builds a PDF with one line of text per page.
func makePDF(texts ...string) []byte {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>"}
	var kids []string
	for i := range texts {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+2*i))
	}
	objs = append(objs, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(texts)),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, t := range texts {
		content := fmt.Sprintf("BT /F1 10 Tf 40 700 Td (%s) Tj ET", t)
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func TestPiecesFollowTheSplit(t *testing.T) {
	if _, err := exec.LookPath("pdfseparate"); err != nil {
		t.Skip("poppler tools are not installed")
	}
	ctx, now, root := context.Background(), time.Now(), t.TempDir()
	c, err := catalog.Open(filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	st, err := intake.Store(ctx, c, root, "скан.pdf", bytes.NewReader(makePDF("one", "two", "three")), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	split := func(starts ...int) {
		t.Helper()
		err := c.SaveSplit(ctx, catalog.SplitResult{SHA256: st.SHA256, Status: catalog.SplitDone, Method: "model",
			Engine: "-", Pipeline: 1, Starts: starts, Pages: 3}, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	pop := pages.Poppler{}
	texts := func(first, last int) string {
		t.Helper()
		p := cut.Path(root, catalog.Document{SHA256: st.SHA256, FirstPage: first, LastPage: last})
		layers, err := pop.TextLayer(ctx, p)
		if err != nil {
			t.Fatalf("piece %d-%d: %v", first, last, err)
		}
		for i := range layers {
			layers[i] = strings.TrimSpace(layers[i])
		}
		return strings.Join(layers, "|")
	}

	split(1, 3)
	rep, err := cut.Run(ctx, c, pop, root)
	if err != nil || rep.Made != 2 || rep.Removed != 0 || len(rep.Errors) != 0 {
		t.Fatalf("first run: %+v, %v", rep, err)
	}
	if a, b := texts(1, 2), texts(3, 3); a != "one|two" || b != "three" {
		t.Errorf("pieces: %q and %q", a, b)
	}
	if rep, _ := cut.Run(ctx, c, pop, root); rep.Made != 0 || rep.Removed != 0 {
		t.Errorf("second run redid work: %+v", rep)
	}

	// New boundaries: the pieces are cut again, the old ones go.
	split(1, 2)
	rep, err = cut.Run(ctx, c, pop, root)
	if err != nil || rep.Made != 2 || rep.Removed != 2 {
		t.Fatalf("after a new split: %+v, %v", rep, err)
	}
	if a, b := texts(1, 1), texts(2, 3); a != "one" || b != "two|three" {
		t.Errorf("pieces after a new split: %q and %q", a, b)
	}

	// One document is the file itself: nothing is cut, the pieces go.
	split(1)
	rep, err = cut.Run(ctx, c, pop, root)
	if err != nil || rep.Made != 0 || rep.Removed != 2 {
		t.Fatalf("one document: %+v, %v", rep, err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "cuts", "*", "*")); len(left) != 0 {
		t.Errorf("pieces left: %v", left)
	}
	if _, err := os.Stat(filepath.Join(root, "files")); err != nil {
		t.Errorf("the original must stay: %v", err)
	}
}
