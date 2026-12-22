package http

import (
	"math"
	"net/http"
	"strings"
	"unicode/utf8"

	"telegram-mini-app/internal/domain"
)

// Одинаковый ввод для заказа и прямой продажи. Объём, стоимость и номер
// складской позиции рассчитываются на сервере и из JSON не читаются.
type boardItemRequest struct {
	BoardID   int64   `json:"board_id" validate:"omitempty,gt=0"`
	BoardType string  `json:"board_type"`
	Species   string  `json:"species"`
	HeightMM  int     `json:"height_mm"`
	WidthMM   int     `json:"width_mm"`
	LengthMM  int     `json:"length_mm"`
	Grade     string  `json:"grade"`
	Count     int     `json:"count" validate:"required,gt=0"`
	Price     float64 `json:"price"`
}

func validateBoardItems(w http.ResponseWriter, items []boardItemRequest) bool {
	for i := range items {
		b := &items[i]
		if b.BoardID != 0 {
			// Прежний формат. Даже если передано описание, снимок берём с партии.
			*b = boardItemRequest{BoardID: b.BoardID, Count: b.Count, Price: b.Price}
		} else {
			if !validPDFText(w, b.Species, b.Grade) {
				return false
			}
			switch {
			case b.BoardType != domain.BoardTypeEdged && b.BoardType != domain.BoardTypeUnedged:
				http.Error(w, "выберите обрезную или необрезную доску", http.StatusBadRequest)
				return false
			case strings.TrimSpace(b.Species) == "" || utf8.RuneCountInString(b.Species) > 64:
				http.Error(w, "укажите породу доски длиной до 64 символов", http.StatusBadRequest)
				return false
			case b.HeightMM <= 0 || b.HeightMM > math.MaxInt32 || b.LengthMM <= 0 || b.LengthMM > math.MaxInt32 ||
				b.WidthMM < 0 || b.WidthMM > math.MaxInt32 || (b.WidthMM == 0 && b.BoardType == domain.BoardTypeEdged):
				http.Error(w, "проверьте толщину, ширину и длину доски в миллиметрах", http.StatusBadRequest)
				return false
			}
		}
		if b.Count > math.MaxInt32 {
			http.Error(w, "слишком большое количество досок", http.StatusBadRequest)
			return false
		}
		if !domain.ValidMoney(b.Price) {
			http.Error(w, "укажите неотрицательную цену за м³ с точностью до копеек", http.StatusBadRequest)
			return false
		}
	}
	return true
}
