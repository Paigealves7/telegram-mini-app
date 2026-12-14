package http

import (
	"strings"
	"testing"
)

func TestReadBoardReceipt(t *testing.T) {
	body := strings.NewReader(`{
		"date":"2026-01-02","comment":" Остатки ","user_id":99,"organization_id":44,
		"boards":[
			{"height_mm":25,"width_mm":150,"length_mm":6000,"species":" Сосна ","grade":" А ","count":2,"volume_m3":99,"id":1,"price_per_m3":90},
			{"height_mm":25,"width_mm":150,"length_mm":6000,"species":"Ель","count":1}
		]}`)
	got, err := readBoardReceipt(body, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.UserID != 7 || got.OrganizationID != 0 || got.Date != "2026-01-02" || got.Comment != "Остатки" || len(got.Boards) != 2 {
		t.Fatalf("неверные данные поступления: %+v", got)
	}
	b := got.Boards[0]
	if b.Species != "Сосна" || b.Grade != "А" || b.ID != 0 || b.PricePerM3 != nil || b.VolumeM3 != 0.045 || got.Boards[1].VolumeM3 != 0.023 {
		t.Fatalf("неверные позиции: %+v", got.Boards)
	}
}

func TestReadBoardReceiptValidation(t *testing.T) {
	const row = `{"height_mm":50,"width_mm":100,"length_mm":6000,"count":1,"species":"Ель"}`
	const valid = `{"boards":[` + row + `]}`
	if got, err := readBoardReceipt(strings.NewReader(valid), 7); err != nil || got.Date == "" {
		t.Fatalf("не подставлена дата: %+v %v", got, err)
	}
	for name, body := range map[string]string{
		"пусто":                `{"boards":[]}`,
		"много":                `{"boards":[` + strings.Repeat(row+",", 100) + row + `]}`,
		"дата":                 `{"date":"2026-02-29",` + valid[1:],
		"комментарий":          `{"comment":"` + strings.Repeat("а", 501) + `",` + valid[1:],
		"порода":               strings.Replace(valid, "Ель", "  ", 1),
		"нулевой символ":       strings.Replace(valid, "Ель", `Ель\u0000`, 1),
		"сорт":                 strings.Replace(valid, `"species"`, `"grade":"`+strings.Repeat("А", 65)+`","species"`, 1),
		"дробное количество":   strings.Replace(valid, `"count":1`, `"count":1.5`, 1),
		"нулевое количество":   strings.Replace(valid, `"count":1`, `"count":0`, 1),
		"отрицательный размер": strings.Replace(valid, "6000", "-1", 1),
		"переполнение":         strings.ReplaceAll(strings.ReplaceAll(valid, "6000", "2147483647"), "100", "2147483647"),
		"нулевой объём":        strings.Replace(valid, "6000", "1", 1),
		"вторая позиция":       `{"boards":[` + row + `,{}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := readBoardReceipt(strings.NewReader(body), 7); err == nil || got != nil {
				t.Fatalf("приняты некорректные данные: %+v", got)
			}
		})
	}
}
