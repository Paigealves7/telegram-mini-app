package service

import (
	"testing"

	"telegram-mini-app/internal/domain"
)

func TestAmountInWords(t *testing.T) {
	tests := []struct {
		in   float64
		want string
	}{
		{0, "Ноль рублей 00 копеек"},
		{1, "Один рубль 00 копеек"},
		{1.005, "Один рубль 01 копейка"},
		{2, "Два рубля 00 копеек"},
		{5, "Пять рублей 00 копеек"},
		{11, "Одиннадцать рублей 00 копеек"},
		{21.5, "Двадцать один рубль 50 копеек"},
		{105.02, "Сто пять рублей 02 копейки"},
		{1234.56, "Одна тысяча двести тридцать четыре рубля 56 копеек"},
		{2000, "Две тысячи рублей 00 копеек"},
		{11000.01, "Одиннадцать тысяч рублей 01 копейка"},
		{21000, "Двадцать одна тысяча рублей 00 копеек"},
		{121000, "Сто двадцать одна тысяча рублей 00 копеек"},
		{362000, "Триста шестьдесят две тысячи рублей 00 копеек"},
		{1000000, "Один миллион рублей 00 копеек"},
		{2500000.99, "Два миллиона пятьсот тысяч рублей 99 копеек"},
		{1000000000, "Один миллиард рублей 00 копеек"},
	}
	for _, tt := range tests {
		if got := amountInWords(tt.in); got != tt.want {
			t.Errorf("amountInWords(%v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestFormatMoney(t *testing.T) {
	tests := []struct {
		in   float64
		want string
	}{
		{0.0, "0,00"},
		{1.005, "1,01"},
		{domain.LineTotal(12345, 0.009), "111,11"},
		{9000.0, "9 000,00"},
		{1234567.891, "1 234 567,89"},
		{12.5, "12,50"},
		{100.0, "100,00"},
		{999999.99, "999 999,99"},
	}
	for _, tt := range tests {
		if got := formatMoney(tt.in); got != tt.want {
			t.Errorf("formatMoney(%v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestFormatVolumeAndInt(t *testing.T) {
	if got := formatVolume(3.421); got != "3,421" {
		t.Errorf("formatVolume = %q", got)
	}
	if got := formatInt(1234567); got != "1 234 567" {
		t.Errorf("formatInt = %q", got)
	}
}

func TestItemTitle(t *testing.T) {
	l := domain.OrderLine{BoardID: 7, Species: "Сосна", Grade: "1", HeightMM: 50, WidthMM: 150, LengthMM: 6000}
	if got := itemTitle(l); got != "Доска обрезная Сосна 150×50×6000 мм, сорт 1" {
		t.Errorf("itemTitle = %q", got)
	}
	if got := itemTitle(domain.OrderLine{BoardID: 7}); got != "Позиция склада №7" {
		t.Errorf("itemTitle(empty) = %q", got)
	}
	l.BoardType = domain.BoardTypeUnedged
	if got := itemTitle(l); got != "Необрезная доска Сосна 150×50×6000 мм (сред. ширина), сорт 1" {
		t.Errorf("itemTitle(unedged) = %q", got)
	}
	l.WidthMM = 0
	if got := itemTitle(l); got != "Необрезная доска Сосна 50 мм · 6 м, сорт 1" {
		t.Errorf("itemTitle(unedged without width) = %q", got)
	}
	l.LengthMM = 3450
	if got := itemTitle(l); got != "Необрезная доска Сосна 50 мм · 3,45 м, сорт 1" {
		t.Errorf("itemTitle(unedged fractional length) = %q", got)
	}
}

func TestPDFResponsible(t *testing.T) {
	for _, tc := range []struct {
		user *domain.User
		want string
	}{
		{&domain.User{DisplayName: "  Фёдор 👷🏾‍♂️  Иванов\n", TGUsername: "foreman", Role: domain.RoleMaster}, "Фёдор Иванов"},
		{&domain.User{DisplayName: "Әлиә Ҡасимова @boss", Role: domain.RoleManager}, "Әлиә Ҡасимова"},
		{&domain.User{DisplayName: "Илья", TGUsername: "ilya"}, "Илья"},
		{&domain.User{DisplayName: "Петрова-Соколова"}, "Петрова-Соколова"},
		{&domain.User{DisplayName: "@foreman", TGUsername: "foreman", Role: domain.RoleMaster}, "Мастер"},
		{&domain.User{DisplayName: ".🔥", TGUsername: "boss", Role: domain.RoleManager}, "Руководитель"},
		{&domain.User{Username: "tg_123", TGUsername: "boss", Role: domain.RoleManager}, "Руководитель"},
		{nil, "Не указан"},
	} {
		if got := pdfResponsible(tc.user); got != tc.want {
			t.Errorf("pdfResponsible(%+v) = %q, ожидалось %q", tc.user, got, tc.want)
		}
	}
}
