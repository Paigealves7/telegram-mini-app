package domain

import (
	"errors"
	"regexp"
	"strings"
)

var ErrPDFText = errors.New("Эмодзи и спецсимволы запрещены, чтобы корректно формировалась PDF-накладная")

// Подмножество DejaVu Sans и DejaVu Sans Condensed для документов.
// При изменениях синхронизировать с web/index.html и web/admin.html.
var invalidPDFText = regexp.MustCompile("[^\r\n\u0020-\u007E" +
	"\u00A0-\u00A8\u00AA-\u00AC\u00AF-\u024F" +
	"\u0400-\u0481\u048A-\u0525\u1E00-\u1EFB" +
	"\u2010-\u2015\u2018-\u201A\u201C-\u201E\u2022\u2026\u202F\u2030" +
	"\u2039-\u203A\u20AC\u20BD\u2116\u2212]")

// ValidatePDFText проверяет значения до обрезки пробелов и записи в БД.
func ValidatePDFText(values ...string) error {
	for _, s := range values {
		if invalidPDFText.MatchString(s) {
			return ErrPDFText
		}
	}
	return nil
}

var pdfSpaces = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ", "\t", " ")
var pdfKeycap = regexp.MustCompile("[0-9#*]\uFE0F?\u20E3")

// SanitizePDFText очищает данные старых записей и внешних профилей для fpdf.
func SanitizePDFText(s string) string {
	s = pdfSpaces.Replace(s)
	// Удаляем клавишу целиком, иначе от эмодзи останется лишняя цифра.
	if strings.ContainsRune(s, '\u20E3') {
		s = pdfKeycap.ReplaceAllString(s, "")
	}
	return invalidPDFText.ReplaceAllString(s, "")
}
