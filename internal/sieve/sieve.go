// Package sieve decides whether an item an assistant sent on its own is a
// document at all (ADR-0009): a chat assistant sends every attachment and
// the library keeps only papers. Too little text is not a document; for the
// rest a model reads the text and judges.
package sieve

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/wildcar/librarian/internal/layers"
	"github.com/wildcar/librarian/internal/router"
)

// MinChars is how many letters and digits a document has at least: less is a
// caption on a photo (the threshold «ИИшечка» used).
const MinChars = 40

// MaxChars is how much of the text the model reads.
const MaxChars = 12000

// DefaultModel judges; the cheap text model of the other text stages.
const DefaultModel = layers.DefaultModel

// Prompt follows the one «ИИшечка» filed documents by, with the doubt turned
// the other way: the owner can delete a kept item, a dropped one is lost.
const Prompt = `Ты разбираешь бумаги семейного архива. По тексту реши, документ ли это.
Документ — бумага, к которой человек вернётся: рецепт, назначение врача, анализы, заключение,
справка, квитанция, чек, счёт, договор, официальное письмо, выписка, инструкция, удостоверение.
Не документ: обычное фото с подписью или вывеской, мем, скриншот переписки или приложения,
заметка в пару слов, черновик вопроса, случайный текст.
Сомневаешься — считай, что документ.
Ответь только JSON вида {"document": true} или {"document": false}.

`

// Enough reports whether a text is long enough to be a document.
func Enough(text string) bool {
	n := 0
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if n++; n >= MinChars {
				return true
			}
		}
	}
	return false
}

// Judge asks the model whether the text is a document. A reply that cannot
// be read counts as a document: nothing is dropped on a misunderstanding.
func Judge(ctx context.Context, m router.Chatter, account, name, text string) (document bool, costUSD float64, err error) {
	if r := []rune(text); len(r) > MaxChars {
		text = string(r[:MaxChars])
	}
	reply, err := m.Chat(ctx, router.ChatRequest{Account: account, Model: DefaultModel,
		Text: Prompt + "Имя файла: " + name + "\n\nТекст:\n" + text})
	if err != nil {
		return true, 0, err
	}
	s := reply.Text
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		var v struct {
			Document *bool `json:"document"`
		}
		if json.Unmarshal([]byte(s[i:j+1]), &v) == nil && v.Document != nil {
			return *v.Document, reply.CostUSD, nil
		}
	}
	return true, reply.CostUSD, nil
}
