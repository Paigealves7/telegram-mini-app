package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"telegram-mini-app/internal/domain"
)

func TestPoleOperationRole(t *testing.T) {
	for _, test := range []struct {
		role, body string
		code       int
	}{
		{"worker", `{"poles":[{"species":"Ель","length_mm":3000,"count":3}]}`, 403},
		{"worker", `{"log_id":1,"log_count":1,"poles":[]}`, 400},
		{"manager", `{"log_id":-1,"log_count":2,"poles":[]}`, 400},
		{"master", `{"poles":[{"species":" ","length_mm":3000,"count":1}]}`, 400},
		{"manager", `{"poles":[{"species":"Ель","diameter_mm":-1,"length_mm":3000,"count":1}]}`, 400},
	} {
		r := httptest.NewRequest(http.MethodPost, "/pole-operations", strings.NewReader(test.body))
		ctx := context.WithValue(r.Context(), UserContextKey, &Claims{OrganizationID: 1, UserID: 1, Role: test.role})
		w := httptest.NewRecorder()
		(PoleHandler{}).Create(w, r.WithContext(ctx))
		if w.Code != test.code {
			t.Errorf("%s %s: %d вместо %d", test.role, test.body, w.Code, test.code)
		}
	}
}

func TestTimberPacking(t *testing.T) {
	log := domain.LogTradeItem{ID: 8, LogID: 1, Count: 1, Price: 1.55, VolumeM3: 999, Amount: 999}
	pole := domain.PoleTradeItem{Species: " Ель ", LengthMM: 2500, Count: 2, Price: 1.25, Amount: 999, PackedCount: 3, PoleID: 1}
	a, b := domain.OrderPacking{LogItem: &log}, domain.OrderPacking{PoleItem: &pole}
	if !validateOrderPacking(httptest.NewRecorder(), &a, nil) || a.LogItem.ID != log.ID || a.LogItem.VolumeM3 != 0 || a.LogItem.Amount != 0 {
		t.Fatal("доверяем объёму или сумме брёвен из запроса")
	}
	if !validateOrderPacking(httptest.NewRecorder(), &b, nil) || b.PoleItem.Species != "Ель" || b.PoleItem.PackedCount != 0 || b.PoleItem.PoleID != 0 || b.PoleItem.Amount != 0 {
		t.Fatal("неверная обработка запроса на заказ столбов")
	}
	qty := 0
	c := domain.OrderPacking{PoleItemID: 1}
	if !validateOrderPacking(httptest.NewRecorder(), &c, &qty) {
		t.Fatal("нельзя сбросить количество собранных столбов")
	}
}
