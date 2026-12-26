package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
	"telegram-mini-app/internal/service"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

type OrderHandler struct {
	repo       *repository.Repository
	service    *service.OrderService
	pdfService *service.PDFService
	botService *service.BotService
}

// Теперь хендлер принимает и репозиторий, и сервис
func NewOrderHandler(repo *repository.Repository, svc *service.OrderService, pdfSvc *service.PDFService, botSvc *service.BotService) *OrderHandler {
	return &OrderHandler{repo: repo, service: svc, pdfService: pdfSvc, botService: botSvc}
}

type CreateOrderRequest struct {
	LogItems      []domain.LogTradeItem      `json:"log_items" validate:"max=100,dive"`
	PoleItems     []domain.PoleTradeItem     `json:"pole_items" validate:"max=100,dive"`
	FirewoodItems []domain.FirewoodOrderItem `json:"firewood_items" validate:"max=100,dive"`
	ContractorID  int64                      `json:"contractor_id" validate:"required,gt=0"`
	Notes         string                     `json:"notes" validate:"max=1000"`
	DeliveryPrice float64                    `json:"delivery_price" validate:"gte=0"`
	ExtraPrice    float64                    `json:"extra_price" validate:"gte=0"`
	Items         []boardItemRequest         `json:"items" validate:"max=100,dive"`
}

func (h *OrderHandler) CreateOrder(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	user, ok := currentUser(r)
	if !ok {
		http.Error(w, "ошибка авторизации", http.StatusUnauthorized)
		return
	}

	var req CreateOrderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "некорректный JSON", http.StatusBadRequest)
		return
	}

	if !validPDFText(w, req.Notes) || !validateBoardItems(w, req.Items) || !validateTimberItems(w, req.LogItems, req.PoleItems) {
		return
	}
	for _, item := range req.FirewoodItems {
		if !validPDFText(w, string(item.Kind)) {
			return
		}
	}
	if err := Validate.Struct(req); err != nil {
		http.Error(w, validationMessage(err), http.StatusBadRequest)
		return
	}

	for _, p := range req.FirewoodItems {
		if !validFirewoodVolume(p.VolumeM3) {
			http.Error(w, "объём дров: от 0.001 до 100000, до трёх знаков после запятой", 400)
			return
		}
	}
	order := &domain.Order{
		LogItems: req.LogItems, PoleItems: req.PoleItems,
		FirewoodItems: req.FirewoodItems,
		MasterID:      user.UserID, // из JWT; мастер заказа = тот, кто его создал
		ContractorID:  req.ContractorID,
		Notes:         req.Notes,
		DeliveryPrice: req.DeliveryPrice,
		ExtraPrice:    req.ExtraPrice,
		Status:        domain.OrderStatusNew,
	}

	items := make([]domain.OrderItem, len(req.Items))
	for i, b := range req.Items {
		items[i] = domain.OrderItem{
			BoardID: b.BoardID, Count: b.Count, Price: b.Price, BoardType: b.BoardType,
			Species: b.Species, Grade: b.Grade, HeightMM: b.HeightMM, WidthMM: b.WidthMM, LengthMM: b.LengthMM,
		}
	}
	result, err := h.service.CreateOrder(r.Context(), orgID, order, items)
	if err != nil {
		tradeError(w, r, "не удалось создать заказ", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(result)
}

// PackOrder заменяет выбор партий одной строки. При item_id = 0 добавляет строку.
func (h *OrderHandler) PackOrder(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	id, ok := parseOrderID(r)
	if !ok {
		http.Error(w, "неверный ID заказа", http.StatusBadRequest)
		return
	}
	var input struct {
		domain.OrderPacking
		PackedCount *int `json:"packed_count"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "некорректный JSON", http.StatusBadRequest)
		return
	}
	req := input.OrderPacking
	if !validateOrderPacking(w, &req, input.PackedCount) {
		return
	}
	order, err := h.repo.PackOrder(r.Context(), orgID, id, req)
	switch {
	case err == nil:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(order)
	case errors.Is(err, repository.ErrOrderNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, repository.ErrOrderClosed):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		tradeError(w, r, "не удалось изменить комплектацию заказа", err)
	}
}

func (h *OrderHandler) GetOrder(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	id, ok := parseOrderID(r)
	if !ok {
		http.Error(w, "неверный ID заказа", http.StatusBadRequest)
		return
	}
	order, err := h.repo.GetOrderByID(r.Context(), orgID, id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		http.Error(w, "заказ не найден", http.StatusNotFound)
	case err != nil:
		serverError(w, r, "не удалось получить заказ", err)
	default:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(order)
	}
}

func (h *OrderHandler) GetOrders(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok || !validPDFText(w, r.URL.Query()["q"]...) {
		return
	}
	limit, offset := pageParams(r, 200, 1000)

	orders, err := h.repo.GetOrders(r.Context(), orgID, limit, offset)
	if err != nil {
		serverError(w, r, "не удалось получить заказы", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(orders)
}

func (h *OrderHandler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "неверный ID заказа", http.StatusBadRequest)
		return
	}
	var req struct {
		Status domain.OrderStatus `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "некорректный JSON", http.StatusBadRequest)
		return
	}
	if !validPDFText(w, string(req.Status)) {
		return
	}
	err = h.repo.UpdateOrderStatus(r.Context(), orgID, id, req.Status)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, repository.ErrInvalidOrderStatus):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, repository.ErrOrderNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, repository.ErrOrderClosed), errors.Is(err, repository.ErrOrderHasPayments):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		serverError(w, r, "не удалось изменить статус заказа", err)
	}
}

func (h *OrderHandler) CompleteOrder(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	orderID, ok := parseOrderID(r)
	if !ok {
		http.Error(w, "неверный ID заказа", http.StatusBadRequest)
		return
	}

	claims, ok := r.Context().Value(UserContextKey).(*Claims)
	if !ok {
		http.Error(w, "ошибка авторизации", http.StatusUnauthorized)
		return
	}

	var req struct {
		ExpectedUpdatedAt time.Time `json:"expected_updated_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "Некорректная версия заказа", http.StatusBadRequest)
		return
	}
	err := h.service.CompleteOrder(r.Context(), orgID, orderID, claims.UserID, req.ExpectedUpdatedAt)
	if err != nil {
		// Тексты ошибок сервиса уже понятны пользователю; код выбираем по типу.
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, repository.ErrOrderNotFound):
			status = http.StatusNotFound
		case errors.Is(err, repository.ErrOrderChanged), errors.Is(err, repository.ErrInsufficientStock), errors.Is(err, repository.ErrInsufficientLogs), errors.Is(err, repository.ErrLogNotFound), errors.Is(err, repository.ErrStockChanged), errors.Is(err, repository.ErrOrderClosed):
			status = http.StatusConflict
		case errors.Is(err, repository.ErrOrderEmpty), errors.Is(err, repository.ErrBoardNotFound), errors.Is(err, repository.ErrInvalidAmount), errors.Is(err, repository.ErrInvalidPole):
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"success"}`))
}
