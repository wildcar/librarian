package sieve_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/wildcar/librarian/internal/router"
	"github.com/wildcar/librarian/internal/sieve"
)

type fake struct {
	reply string
	err   error
	asked string
}

func (f *fake) Chat(_ context.Context, r router.ChatRequest) (router.ChatReply, error) {
	f.asked = r.Text
	return router.ChatReply{Text: f.reply}, f.err
}

func TestEnough(t *testing.T) {
	if sieve.Enough("Кот на диване!!! 2026") {
		t.Error("a caption counted as a document")
	}
	if !sieve.Enough("Справка дана Иванову Петру Сергеевичу в том, что он здоров. 12.09.2023") {
		t.Error("a certificate is too short")
	}
}

func TestJudge(t *testing.T) {
	ctx := context.Background()
	for reply, want := range map[string]bool{
		`{"document": true}`:                    true,
		"```json\n{\"document\": false}\n```":   false,
		`Думаю, что это {"document":false} да.`: false,
		`не знаю`:                               true, // unreadable: kept
	} {
		f := &fake{reply: reply}
		got, _, err := sieve.Judge(ctx, f, "acc", "фото.jpg", strings.Repeat("я", sieve.MaxChars+50))
		if err != nil || got != want {
			t.Errorf("reply %q: %v %v, want %v", reply, got, err, want)
		}
		if n := strings.Count(f.asked, "я"); n > sieve.MaxChars+20 {
			t.Errorf("the model was given %d characters", n)
		}
	}
	if got, _, err := sieve.Judge(ctx, &fake{err: errors.New("down")}, "acc", "a", "text"); err == nil || !got {
		t.Errorf("a failed call must keep the item: %v %v", got, err)
	}
}
