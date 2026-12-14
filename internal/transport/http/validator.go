package http

import (
	"net/http"

	"telegram-mini-app/internal/domain"

	"github.com/go-playground/validator/v10"
)

// Глобальный экземпляр валидатора
var Validate = validator.New()

func validPDFText(w http.ResponseWriter, values ...string) bool {
	if err := domain.ValidatePDFText(values...); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}
