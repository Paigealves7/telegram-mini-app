package domain

import "testing"

func TestValidatePDFText(t *testing.T) {
	if err := ValidatePDFText("", "ООО «Ёлка» № 7 — 12,5 м³ × 900 ₽", "Кафе Café, Straße +7 (900) 123-45-67", "Әлия Ғәлиева\r\nІгор Ґалаґан"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"🪵", "𝄞", "☀", "♥", "✅", "©", "®", "™", "1️⃣", "\ufe0f", "\u200d",
		"\u00ad", "\u202e", "\u0000", "\t", "\x7f", "\x80", "\ufffd", "漢", "\ue000", "\uffff",
	} {
		if err := ValidatePDFText("Клиент", "Текст"+s, "Сосна"); err != ErrPDFText {
			t.Errorf("ValidatePDFText(%q) = %v, ожидалась ErrPDFText", s, err)
		}
	}
}

func TestSanitizePDFText(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"Иван👷🏽‍♂️ Петров", "Иван Петров"},
		{"Ёлка🎄\r\nсосна\t№ 1 — 3 м³\n500 ₽", "Ёлка сосна № 1 — 3 м³ 500 ₽"},
		{"Заказ #12️⃣3#\u20e3*\ufe0f\u20e3", "Заказ #13"},
		{"❤️☃️🇷🇺\u0000\u202e\u200d\uFFFF\xff", ""},
		{"«Клён» / 50×150×6000, сорт А", "«Клён» / 50×150×6000, сорт А"},
	} {
		got := SanitizePDFText(tc.input)
		if got != tc.want {
			t.Errorf("SanitizePDFText(%q) = %q, ожидалось %q", tc.input, got, tc.want)
		}
		if err := ValidatePDFText(got); err != nil {
			t.Errorf("после очистки %q: %v", got, err)
		}
	}
}
