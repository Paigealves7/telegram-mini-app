package http

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"unicode/utf8"

	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
)

type PoleHandler struct{ repo *repository.Repository }

func (h PoleHandler) Stock(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	stock, err := h.repo.GetPoles(r.Context(), orgID)
	if err != nil {
		serverError(w, r, "не удалось получить остатки столбов", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stock)
}

func (h PoleHandler) List(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	limit, offset := pageParams(r, 100, 500)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	ops, err := h.repo.GetPoleOperations(r.Context(), orgID, limit, offset, q)
	if err != nil {
		serverError(w, r, "не удалось получить операции со столбами", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(ops)
}

func (h PoleHandler) Create(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	user, ok := currentUser(r)
	if !ok {
		http.Error(w, "ошибка авторизации", http.StatusUnauthorized)
		return
	}
	var input struct {
		LogID    int64         `json:"log_id"`
		LogCount int           `json:"log_count"`
		Poles    []domain.Pole `json:"poles"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "некорректный JSON", 400)
		return
	}
	if input.LogID == 0 && domain.Role(user.Role) != domain.RoleManager && domain.Role(user.Role) != domain.RoleMaster {
		http.Error(w, "внесение готовых столбов доступно мастеру и руководителю", http.StatusForbidden)
		return
	}
	if input.LogID < 0 || input.LogCount < 0 || input.LogCount > 1000 || (input.LogID == 0) != (input.LogCount == 0) {
		http.Error(w, "для нарезки выберите позицию и укажите от 1 до 1000 брёвен", 400)
		return
	}
	if len(input.Poles) == 0 || len(input.Poles) > 100 {
		http.Error(w, "добавьте от 1 до 100 позиций столбов", 400)
		return
	}
	for i, p := range input.Poles {
		p.Species = strings.TrimSpace(p.Species)
		if !validPole(w, p.Species, p.LengthMM, p.DiameterMM, p.Count) {
			return
		}
		input.Poles[i] = domain.Pole{Species: p.Species, LengthMM: p.LengthMM, DiameterMM: p.DiameterMM, Count: p.Count}
	}
	op := domain.PoleOperation{LogID: input.LogID, LogCount: input.LogCount, CreatedBy: user.UserID, Poles: input.Poles}
	if err := h.repo.CreatePoleOperation(r.Context(), orgID, &op); err != nil {
		tradeError(w, r, "не удалось внести столбы", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(op)
}

func (h PoleHandler) Adjust(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	id, ok := adminID(w, r)
	if !ok {
		return
	}
	var input struct {
		Count         *int   `json:"count"`
		ExpectedCount *int   `json:"expected_count"`
		Reason        string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "некорректный JSON", 400)
		return
	}
	if input.Count == nil || input.ExpectedCount == nil || *input.Count < 0 || *input.ExpectedCount < 0 || *input.Count > math.MaxInt32 || *input.ExpectedCount > math.MaxInt32 {
		http.Error(w, "укажите исходный и новый остаток столбов в штуках", 400)
		return
	}
	reason, ok := adjustmentReason(w, input.Reason)
	if !ok {
		return
	}
	user, _ := currentUser(r)
	err := h.repo.AdjustPole(r.Context(), orgID, id, user.UserID, *input.Count, *input.ExpectedCount, reason)
	tradeError(w, r, "не удалось изменить остаток столбов", err)
}

func tradeError(w http.ResponseWriter, r *http.Request, action string, err error) {
	switch {
	case errors.Is(err, repository.ErrInvalidPole), errors.Is(err, repository.ErrInvalidSawing):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, repository.ErrLogNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, repository.ErrInsufficientLogs):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		adminResult(w, r, action, err)
	}
}

func validPole(w http.ResponseWriter, species string, length, diameter, count int) bool {
	if !validPDFText(w, species) {
		return false
	}
	if species == "" || utf8.RuneCountInString(species) > 64 || length <= 0 || length > math.MaxInt32 || diameter < 0 || diameter > math.MaxInt32 || count <= 0 || count > math.MaxInt32 {
		http.Error(w, "проверьте породу, длину, диаметр и количество столбов", 400)
		return false
	}
	return true
}

// Принимаем только спецификацию, количество и цену. Снимки, готовность и суммы заполняет репозиторий.
func validateTimberItems(w http.ResponseWriter, logs []domain.LogTradeItem, poles []domain.PoleTradeItem) bool {
	for i, l := range logs {
		if l.LogID <= 0 || l.Count <= 0 || l.Count > math.MaxInt32 || !domain.ValidMoney(l.Price) {
			http.Error(w, "выберите брёвна и укажите количество и цену за м³ с точностью до копеек", 400)
			return false
		}
		logs[i] = domain.LogTradeItem{LogID: l.LogID, Count: l.Count, Price: l.Price}
	}
	for i, p := range poles {
		p.Species = strings.TrimSpace(p.Species)
		if !validPole(w, p.Species, p.LengthMM, p.DiameterMM, p.Count) {
			return false
		}
		if !domain.ValidMoney(p.Price) {
			http.Error(w, "укажите неотрицательную цену за столб с точностью до копеек", 400)
			return false
		}
		poles[i] = domain.PoleTradeItem{Species: p.Species, LengthMM: p.LengthMM, DiameterMM: p.DiameterMM, Count: p.Count, Price: p.Price}
	}
	return true
}

func validateOrderPacking(w http.ResponseWriter, req *domain.OrderPacking, packed *int) bool {
	board := req.ItemID != 0 || req.Picks != nil
	modes := 0
	for _, active := range []bool{board, req.LogItem != nil, req.PoleItem != nil, req.FirewoodItem != nil, req.PoleItemID != 0 || packed != nil} {
		if active {
			modes++
		}
	}
	if modes != 1 || !domain.ValidMoney(req.Price) {
		http.Error(w, "выберите одну позицию заказа и проверьте цену", 400)
		return false
	}
	switch {
	case req.LogItem != nil:
		items := []domain.LogTradeItem{*req.LogItem}
		if !validateTimberItems(w, items, nil) {
			return false
		}
		if req.LogItem.ID < 0 {
			http.Error(w, "неверный номер строки брёвен", 400)
			return false
		}
		items[0].ID = req.LogItem.ID
		req.LogItem = &items[0]
	case req.PoleItem != nil:
		items := []domain.PoleTradeItem{*req.PoleItem}
		if !validateTimberItems(w, nil, items) {
			return false
		}
		req.PoleItem = &items[0]
	case req.FirewoodItem != nil:
		f := req.FirewoodItem
		if (f.Kind != "split" && f.Kind != "round") || !validFirewoodVolume(f.VolumeM3) || !domain.ValidMoney(f.Price) {
			http.Error(w, "проверьте вид, объём и цену дров", 400)
			return false
		}
	case board:
		// Сброс требует явного пустого массива, иначе опечатка в JSON сотрёт выбор.
		if req.ItemID < 0 || req.Picks == nil || (req.ItemID == 0 && len(req.Picks) == 0) {
			http.Error(w, "укажите позицию заказа и выбранные партии", http.StatusBadRequest)
			return false
		}
		for _, p := range req.Picks {
			if p.BoardID <= 0 || p.Count <= 0 {
				http.Error(w, "выберите партию и укажите количество досок больше нуля", http.StatusBadRequest)
				return false
			}
		}
	default:
		if req.PoleItemID <= 0 || packed == nil || *packed < 0 || *packed > math.MaxInt32 {
			http.Error(w, "укажите позицию и количество собранных столбов", 400)
			return false
		}
		req.PackedCount = *packed
	}
	return true
}
