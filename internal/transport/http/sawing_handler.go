package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
)

type SawingHandler struct {
	repo *repository.Repository
}

func NewSawingHandler(repo *repository.Repository) *SawingHandler {
	return &SawingHandler{repo: repo}
}

type CreateSawingRequest struct {
	Date   string            `json:"date" validate:"required"`
	Logs   []domain.SawedLog `json:"logs" validate:"required,min=1,dive"`
	Boards []domain.Board    `json:"boards" validate:"required,min=1,dive"`
}

func (req *CreateSawingRequest) validate() error {
	for i := range req.Boards {
		b := &req.Boards[i]
		if err := domain.ValidatePDFText(b.Species, b.Grade); err != nil {
			return err
		}
		b.Species, b.Grade = strings.TrimSpace(b.Species), strings.TrimSpace(b.Grade)
		if utf8.RuneCountInString(b.Grade) > 64 {
			return fmt.Errorf("доски, позиция %d: сорт может содержать до 64 символов", i+1)
		}
		volume, err := domain.BoardVolume(b.HeightMM, b.WidthMM, b.LengthMM, b.Count)
		if err != nil {
			return fmt.Errorf("доски, позиция %d: %w", i+1, err)
		}
		b.VolumeM3 = volume
		if b.PricePerM3 != nil && !domain.ValidMoney(*b.PricePerM3) {
			return fmt.Errorf("доски, позиция %d: укажите цену с точностью до копеек", i+1)
		}
	}
	if err := Validate.Struct(req); err != nil {
		return errors.New(validationMessage(err))
	}
	for i, item := range req.Logs {
		if item.Count == 0 && item.VolumeM3 == 0 {
			return fmt.Errorf("сырьё, позиция %d: укажите количество брёвен или объём", i+1)
		}
	}
	_, err := parseDate(req.Date)
	return err
}

func (h *SawingHandler) GetList(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	limit, offset := pageParams(r, 100, 500)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	ops, err := h.repo.GetSawingOperations(r.Context(), orgID, limit, offset, q)
	if err != nil {
		serverError(w, r, "не удалось получить историю распилов", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(ops)
}

func (h *SawingHandler) CreateSawing(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	user, ok := currentUser(r)
	if !ok {
		http.Error(w, "ошибка авторизации", http.StatusUnauthorized)
		return
	}

	var req CreateSawingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "некорректный JSON", http.StatusBadRequest)
		return
	}

	if err := req.validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	operation := &domain.SawingOperation{
		WorkerID: user.UserID, // из JWT, а не из тела запроса
		Date:     req.Date,
	}

	result, err := h.repo.CreateSawingOperation(r.Context(), orgID, operation, req.Logs, req.Boards)
	if err != nil {
		respondError(w, r, "не удалось сохранить распил", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(result)
}
