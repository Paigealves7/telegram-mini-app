package service

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"testing"
	"time"
	"unicode/utf16"

	"telegram-mini-app/internal/domain"
)

func TestRenderLegacyOrderPDF(t *testing.T) {
	dir := findFontDir()
	if dir == "" {
		t.Skip("шрифты DejaVu не найдены (задайте PDF_FONT_DIR)")
	}
	s := &PDFService{}
	s.initFonts(dir)
	if s.active == nil {
		t.Fatal(s.fontErr)
	}
	order := sampleOrder()
	order.Notes = "Погрузка🪵\x00☀️"
	lines := sampleLines()
	lines[0].Species, lines[0].Grade = "Со🌲сна", "А✅"
	lines[0].Price, lines[0].VolumeM3 = 12345, 0.009
	author := pdfResponsible(&domain.User{DisplayName: "Иван 👷 Фёдоров", TGUsername: "foreman", Role: domain.RoleMaster})
	data, err := s.renderWith(s.active, order, lines, "Клиент🚚", author, 0.01, "Лес🔥", "И\u200dНН 123")
	if err != nil {
		t.Fatal(err)
	}
	checkPDFPage(t, data, map[string]int{
		"Ответственный:": 1, "Иван Фёдоров": 2, "foreman": 0, "@": 0,
		"Сосна": 1, "сорт А": 1, "Погрузка": 1, "Клиент": 1, "ИНН 123": 3,
		"111,11": 2, "211,11": 2, "211,10": 1, "11 копеек": 1,
	})
}

func TestRenderCatalogOrderPDF(t *testing.T) {
	dir := findFontDir()
	if dir == "" {
		t.Skip("шрифты DejaVu не найдены (задайте PDF_FONT_DIR)")
	}
	s := &PDFService{}
	s.initFonts(dir)
	if s.active == nil {
		t.Fatal(s.fontErr)
	}
	// Дважды по 9 л и 111,11 ₽. Повторный расчёт по 18 л потерял бы копейку.
	total := 222.22
	lines := []domain.OrderLine{{
		BoardType: domain.BoardTypeUnedged, Species: "Ольха", Grade: "2",
		HeightMM: 25, LengthMM: 3400, Count: 2, VolumeM3: .018, Price: 12345, LineTotal: &total,
	}}
	data, err := s.renderWith(s.active, sampleOrder(), lines, "Клиент", "Мастер", .01, "Склад", "ИНН 123")
	if err != nil {
		t.Fatal(err)
	}
	checkPDFPage(t, data, map[string]int{
		"Необрезная": 1, "Ольха": 1, "сорт 2": 1, "№0": 0,
		"222,21": 0, "222,22": 2, "322,22": 2, "322,21": 1, "22 копейки": 1,
	})
}

func TestPackingOrderPDF(t *testing.T) {
	dir := findFontDir()
	if dir == "" {
		t.Skip("шрифты DejaVu не найдены (задайте PDF_FONT_DIR)")
	}
	s := &PDFService{}
	s.initFonts(dir)
	if s.active == nil {
		t.Fatal(s.fontErr)
	}
	order := &domain.Order{Status: domain.OrderStatusNew, CreatedAt: time.Now()}
	render := func(lines []domain.OrderLine, paid float64) []byte {
		t.Helper()
		data, err := s.renderWith(s.active, order, lines, "Клиент", "Мастер", paid, "Склад", "")
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	checkPDFPage(t, render(nil, 0), map[string]int{
		"Предварительный расчёт": 1, "Позиции отсутствуют": 1,
	})
	lines := []domain.OrderLine{{
		BoardType: domain.BoardTypeUnedged, Species: "Ольха", Grade: "2",
		HeightMM: 25, LengthMM: 3400, Count: 2, Price: 1000,
	}}
	checkPDFPage(t, render(lines, 0), map[string]int{
		"заказ не укомплектован": 1, "Ольха": 1, "0,000": 3,
	})
	order.Readiness = 100
	lines[0].VolumeM3 = .089
	checkPDFPage(t, render(lines, 100), map[string]int{
		"Предварительный расчёт": 0, "Переплата:": 1, "11,00": 1, "Остаток долга:": 0,
	})
}

func checkPDFPage(t *testing.T, data []byte, occurrences map[string]int) {
	t.Helper()
	// Ищем только в потоке первой страницы, исключая двоичные файлы шрифтов.
	_, tail, ok := bytes.Cut(data, []byte("stream\n"))
	if !ok {
		t.Fatal("не найден поток страницы PDF")
	}
	reader, err := zlib.NewReader(bytes.NewReader(tail))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	page, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	// fpdf записывает текст страницы в UTF-16BE.
	for text, want := range occurrences {
		var encoded bytes.Buffer
		if err := binary.Write(&encoded, binary.BigEndian, utf16.Encode([]rune(text))); err != nil {
			t.Fatal(err)
		}
		if got := bytes.Count(page, encoded.Bytes()); got != want {
			t.Errorf("текст %q встречается в PDF %d раз, ожидалось %d", text, got, want)
		}
	}
}

// Проверяет, что накладная реально собирается (включая перенос на вторую страницу).
// Нужны шрифты DejaVu: в образе они ставятся через apk, локально задайте PDF_FONT_DIR.
func TestRenderPDF(t *testing.T) {
	dir := findFontDir()
	if dir == "" {
		t.Skip("шрифты DejaVu не найдены (задайте PDF_FONT_DIR)")
	}
	s := &PDFService{company: "Лесопилка Тест", info: "г. Пример, ул. Лесная, 1 · тел. +7 000 000-00-00"}
	s.initFonts(dir)
	if s.active == nil {
		t.Fatalf("ни один шрифт не подошёл: %v", s.fontErr)
	}
	t.Logf("шрифт: %s", s.active.name)

	for _, n := range []int{0, 3, 60} {
		order := &domain.Order{ID: 5, ContractorID: 1, Status: domain.OrderStatusNew, CreatedAt: time.Now(),
			DeliveryPrice: 1500, Notes: "Позвонить за час до приезда"}
		var lines []domain.OrderLine
		for i := 0; i < n; i++ {
			lines = append(lines, domain.OrderLine{BoardID: int64(i + 1), Species: "Лиственница", Grade: "1",
				HeightMM: 50, WidthMM: 150, LengthMM: 6000, Count: 40, VolumeM3: 1.8, Price: 9000})
		}
		data, err := s.renderWith(s.active, order, lines, "ООО «Ромашка»", "Иванов И.", 500, "Лесопилка", "Реквизиты")
		if err != nil {
			t.Fatalf("%d позиций: %v", n, err)
		}
		if !bytes.HasPrefix(data, []byte("%PDF-")) || len(data) < 2000 {
			t.Fatalf("%d позиций: странный PDF (%d байт)", n, len(data))
		}
		t.Log(fmt.Sprintf("%d позиций -> %d байт", n, len(data)))
	}
}

func TestRenderTimberOrderPDF(t *testing.T) {
	log := domain.OrderLine{Kind: "log", Species: "Сосна", LengthMM: 6000, DiameterMM: 240, Count: 1, VolumeM3: .320, Price: 6000}
	pole := domain.OrderLine{Kind: "pole", Species: "Сосна", LengthMM: 3000, DiameterMM: 180, Count: 3, Price: 105.27}
	short := domain.OrderLine{Kind: "pole", Species: "Ель", LengthMM: 2500, Count: 1}
	if itemTitle(log) != "Бревно Сосна Ø240 мм · 6 м" || itemTitle(pole) != "Столб Сосна 3 м · Ø180 мм" || itemTitle(short) != "Столб Ель 2,5 м" {
		t.Fatalf("наименования %q %q %q", itemTitle(log), itemTitle(pole), itemTitle(short))
	}
	dir := findFontDir()
	if dir == "" {
		t.Skip("укажите PDF_FONT_DIR")
	}
	s := &PDFService{}
	s.initFonts(dir)
	if s.active == nil {
		t.Fatal(s.fontErr)
	}
	render := func(lines []domain.OrderLine) []byte {
		t.Helper()
		data, err := s.renderWith(s.active, sampleOrder(), lines, "Клиент", "Мастер", 85.81, "Склад", "")
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	lines := append(sampleLines(), log, pole, domain.OrderLine{FirewoodKind: "round", VolumeM3: .25, Price: 2000})
	checkPDFPage(t, render(lines), map[string]int{
		"Ø240": 1, "Ø180": 1, "за м³": 3, "за шт": 1, "шт / м³": 2,
		"315,81": 1, "1,020": 2, formatMoney(6885.81): 2, formatMoney(6800): 1,
	})
	checkPDFPage(t, render([]domain.OrderLine{pole}), map[string]int{
		"за шт": 1, "за м³": 0, "0,000": 0, "Итого объём": 0, "—": 1, "415,81": 2,
	})
}
