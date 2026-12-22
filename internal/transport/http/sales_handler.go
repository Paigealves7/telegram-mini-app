package http

import (
	"encoding/json"
	"net/http"
	"strings"

	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
	"telegram-mini-app/internal/service"
)

type SalesHandler struct {
	service *service.SalesService
	repo    *repository.Repository
}

func NewSalesHandler(service *service.SalesService, repo *repository.Repository) *SalesHandler {
	return &SalesHandler{service: service, repo: repo}
}

func (h *SalesHandler) GetList(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	limit, offset := pageParams(r, 100, 500)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	sales, err := h.repo.GetSales(r.Context(), orgID, limit, offset, q)
	if err != nil {
		serverError(w, r, "не удалось получить историю продаж", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(sales)
}

type CreateSaleRequest struct {
	ContractorID  int64              `json:"contractor_id" validate:"required,gt=0"`
	TruckNumber   string             `json:"truck_number" validate:"required,max=20"`
	DeliveryPrice float64            `json:"delivery_price" validate:"gte=0"`
	ExtraPrice    float64            `json:"extra_price" validate:"gte=0"`
	Items         []boardItemRequest `json:"items" validate:"required,min=1,dive"`
}

func (h *SalesHandler) CreateSale(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	var req CreateSaleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "некорректный JSON", http.StatusBadRequest)
		return
	}

	if !validateBoardItems(w, req.Items) {
		return
	}
	if err := Validate.Struct(req); err != nil {
		http.Error(w, validationMessage(err), http.StatusBadRequest)
		return
	}

	// Извлекаем ID пользователя из контекста (токен)
	claims, ok := r.Context().Value(UserContextKey).(*Claims)
	if !ok {
		http.Error(w, "ошибка авторизации", http.StatusUnauthorized)
		return
	}

	sale := &domain.Sale{
		ContractorID:  req.ContractorID,
		TruckNumber:   req.TruckNumber,
		DeliveryPrice: req.DeliveryPrice,
		ExtraPrice:    req.ExtraPrice,
		CreatedBy:     claims.UserID,
	}

	items := make([]domain.SaleItem, len(req.Items))
	for i, b := range req.Items {
		items[i] = domain.SaleItem{
			BoardID: b.BoardID, Count: b.Count, Price: b.Price, BoardType: b.BoardType,
			Species: b.Species, Grade: b.Grade, HeightMM: b.HeightMM, WidthMM: b.WidthMM, LengthMM: b.LengthMM,
		}
	}
	result, err := h.service.CreateSale(r.Context(), orgID, sale, items)
	if err != nil {
		respondError(w, r, "не удалось провести продажу", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(result)
}
