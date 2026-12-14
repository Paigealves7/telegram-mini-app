package http

import (
	"encoding/json"
	"net/http"
	"strings"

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

	for _, board := range req.Boards {
		if !validPDFText(w, board.Species, board.Grade) {
			return
		}
	}
	if err := Validate.Struct(req); err != nil {
		http.Error(w, validationMessage(err), http.StatusBadRequest)
		return
	}

	if _, err := parseDate(req.Date); err != nil {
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
