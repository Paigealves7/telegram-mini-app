package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
	"telegram-mini-app/internal/service"

	"github.com/go-chi/chi/v5"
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

	if !validPDFText(w, req.Notes) || !validateBoardItems(w, req.Items) {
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

	if len(req.Items)+len(req.FirewoodItems) == 0 {
		http.Error(w, "добавьте позиции заказа", 400)
		return
	}
	for _, p := range req.FirewoodItems {
		if !validFirewoodVolume(p.VolumeM3) {
			http.Error(w, "объём дров: от 0.001 до 100000, до трёх знаков после запятой", 400)
			return
		}
	}
	order := &domain.Order{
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
		respondError(w, r, "не удалось создать заказ", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(result)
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

// НОВЫЙ МЕТОД: Завершение заказа
func (h *OrderHandler) CompleteOrder(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	orderIDStr := chi.URLParam(r, "id")
	orderID, err := strconv.ParseInt(orderIDStr, 10, 64)
	if err != nil {
		http.Error(w, "неверный ID заказа", http.StatusBadRequest)
		return
	}

	claims, ok := r.Context().Value(UserContextKey).(*Claims)
	if !ok {
		http.Error(w, "ошибка авторизации", http.StatusUnauthorized)
		return
	}

	err = h.service.CompleteOrder(r.Context(), orgID, orderID, claims.UserID)
	if err != nil {
		// Тексты ошибок сервиса уже понятны пользователю; код выбираем по типу.
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, repository.ErrOrderNotFound):
			status = http.StatusNotFound
		case errors.Is(err, repository.ErrInsufficientStock), errors.Is(err, repository.ErrStockChanged):
			http.Error(w, err.Error()+". Пересчитайте заказ перед завершением.", http.StatusConflict)
			return
		case errors.Is(err, repository.ErrOrderClosed):
			status = http.StatusConflict
		case errors.Is(err, repository.ErrOrderEmpty), errors.Is(err, repository.ErrBoardNotFound), errors.Is(err, repository.ErrInvalidAmount):
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"success"}`))
}
