package embed

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wildcar/librarian/internal/catalog"
	"github.com/wildcar/librarian/internal/index"
)

// TestLive checks search by meaning against the real embedding service, on
// made-up papers: LIBRARIAN_EMBED_LIVE=http://127.0.0.1:8091 go test
// ./internal/embed -run Live -v. It is how the fences in
// catalog/vectors.go are checked after a change of the model.
func TestLive(t *testing.T) {
	url := os.Getenv("LIBRARIAN_EMBED_LIVE")
	if url == "" {
		t.Skip("LIBRARIAN_EMBED_LIVE is not set")
	}
	ctx := context.Background()
	c, err := catalog.Open(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	papers := []struct{ name, labels, summary, essential string }{
		{"рецепт", "Рецепт на препарат терапевт рецепт", "Рецепт на лекарственный препарат, выписанный терапевтом поликлиники: дозировка, схема приёма и срок лечения.",
			"Рецепт. Пациент: Иванова Мария Петровна, 1952 г.р. Лориста 50 мг, по 1 таблетке утром ежедневно, 3 месяца. Врач-терапевт Сидорова А. В. Поликлиника № 4. Дата: 12.03.2026."},
		{"свет", "Счёт за электроэнергию счёт", "Счёт на оплату электроэнергии за месяц: показания счётчика, расход и сумма к оплате.",
			"Счёт на оплату электроэнергии за октябрь 2026. Лицевой счёт 4455667. Показания счётчика: 15320 кВт·ч, расход 210 кВт·ч. К оплате 1 386 руб. 00 коп. Оплатить до 25.11.2026. Энергосбыт."},
		{"аренда", "Договор найма квартиры договор", "Договор найма жилого помещения между двумя физическими лицами: срок, плата и залог.",
			"Договор найма жилого помещения. Наймодатель Петров И. И. передаёт нанимателю Смирнову А. А. квартиру по адресу г. Москва, ул. Лесная, д. 5, кв. 12 на срок 11 месяцев. Плата 55 000 руб. в месяц, вносится до 5 числа. Залог 55 000 руб."},
		{"анализ", "Общий анализ крови анализ", "Результаты общего анализа крови из лаборатории: показатели в пределах нормы.",
			"Общий анализ крови от 03.09.2026. Гемоглобин 128 г/л (норма 120–140), лейкоциты 6,1, тромбоциты 240, СОЭ 12 мм/ч. Лаборатория Инвитро."},
		{"эхо", "Протокол эхокардиографии кардиолог протокол", "Протокол эхокардиографии с заключением кардиолога.",
			"Эхокардиография. Заключение: фракция выброса 58 %, полости сердца не расширены, умеренная гипертрофия миокарда левого желудочка, клапаны без значимой патологии. Кардиолог Орлов П. С."},
		{"осаго", "Полис ОСАГО страховой полис", "Полис обязательного страхования автогражданской ответственности: автомобиль, срок и премия.",
			"Страховой полис ОСАГО серия ХХХ № 0123456789. Страхователь Кузнецов Д. А. Транспортное средство Kia Rio, госномер А123ВС77. Срок страхования с 01.02.2026 по 31.01.2027. Премия 8 420 руб."},
	}
	name := map[string]string{}
	for i, p := range papers {
		id := addDoc(t, c, strings.Repeat(fmt.Sprint(i+1), 64), p.summary, p.essential)
		if err := c.SaveDescription(ctx, id, p.summary, catalog.Description{Title: p.labels}); err != nil {
			t.Fatal(err)
		}
		name[id] = p.name
	}
	if _, err := index.Run(ctx, c, time.Now()); err != nil {
		t.Fatal(err)
	}
	e := New(url)
	if made, err := Sync(ctx, c, e); err != nil || made != len(papers) {
		t.Fatalf("vectors: %d documents, %v", made, err)
	}
	for _, q := range []struct{ text, first string }{
		{"таблетки от давления", "рецепт"},
		{"лекарство от гипертонии", "рецепт"},
		{"коммуналка за электричество", "свет"},
		{"сколько я плачу за съёмное жильё", "аренда"},
		{"что приготовить на ужин", ""},
		{"спасибо, всё понятно", ""},
		{"как настроить телевизор", ""},
		{"когда день рождения у внука", ""},
		{"что мне выписал терапевт", "рецепт"},
		{"сколько платить за свет", "свет"},
		{"когда заканчивается страховка на машину", "осаго"},
		{"сколько стоит аренда квартиры", "аренда"},
		{"какой у меня гемоглобин", "анализ"},
		{"как работает сердце по узи", "эхо"},
		{"какая завтра погода", ""},
		{"привет, как дела", ""},
		{"расскажи анекдот", ""},
		{"напомни позвонить маме в пятницу", ""},
	} {
		model, v, err := e.Embed(ctx, q.text, Query)
		if err != nil {
			t.Fatal(err)
		}
		words, _, err := c.Search(ctx, catalog.SearchQuery{Text: q.text, AnyWord: true})
		if err != nil {
			t.Fatal(err)
		}
		both, _, err := c.Search(ctx, catalog.SearchQuery{Text: q.text, AnyWord: true, Vector: v, VectorModel: model})
		if err != nil {
			t.Fatal(err)
		}
		var w, b []string
		for _, h := range words {
			w = append(w, name[h.DocID])
		}
		for _, h := range both {
			b = append(b, name[h.DocID])
		}
		t.Logf("%-42s by words %v, with meaning %v", q.text, w, b)
		switch {
		case q.first == "" && len(b) > len(w):
			t.Errorf("%q: meaning added %v to a question about nothing here", q.text, b)
		case q.first != "" && (len(b) == 0 || b[0] != q.first):
			t.Errorf("%q: %v, want %q first", q.text, b, q.first)
		}
	}
}
