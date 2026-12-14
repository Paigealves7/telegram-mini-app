package http

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"telegram-mini-app/internal/domain"

	"github.com/go-chi/chi/v5"
)

func TestPDFTextRejectedBeforeDatabase(t *testing.T) {
	var orders OrderHandler
	var contractors DictHandler
	var orgs OrganizationHandler
	var arrivals ArrivalHandler
	var sawing SawingHandler
	var admin AdminHandler
	for _, tc := range []struct {
		name, method, path, body string
		handler                  http.HandlerFunc
	}{
		{"комментарий", "POST", "/orders", `{"notes":"Погрузка 🚚"}`, orders.CreateOrder},
		{"порода", "POST", "/orders", `{"items":[{"species":"Сосна☀"}]}`, orders.CreateOrder},
		{"сорт", "POST", "/orders", `{"items":[{"grade":"1️⃣"}]}`, orders.CreateOrder},
		{"дрова", "POST", "/orders", `{"firewood_items":[{"kind":"split🔥"}]}`, orders.CreateOrder},
		{"статус", "PUT", "/orders/1/status", `{"status":"new✅"}`, orders.UpdateStatus},
		{"поиск заказов", "GET", "/orders?q=%F0%9F%9A%9A", "", orders.GetOrders},
		{"поиск клиентов", "GET", "/contractors?q=abc&q=%E2%9C%85", "", contractors.GetContractors},
		{"клиент", "POST", "/contractors", `{"name":"Иван ❤️","is_client":true}`, contractors.CreateContractor},
		{"изменение клиента", "PUT", "/contractors/1", `{"name":"Иван\t","is_client":true}`, contractors.UpdateContractor},
		{"название организации", "POST", "/admin/organizations", `{"name":"Лес🪵"}`, orgs.Create},
		{"реквизиты", "PUT", "/admin/organizations/1", `{"name":"Лес","company_info":"\u0000"}`, orgs.Update},
		{"приход леса", "POST", "/arrivals", `{"items":[{"species":"Ель🌲"}]}`, arrivals.CreateArrival},
		{"распил", "POST", "/sawing", `{"boards":[{"grade":"木"}]}`, sawing.CreateSawing},
		{"правка доски", "PUT", "/boards/1", `{"species":"\tЕль"}`, admin.UpdateBoard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			ctx := context.WithValue(r.Context(), UserContextKey, &Claims{UserID: 1, OrganizationID: 1})
			route := chi.NewRouteContext()
			route.URLParams.Add("id", "1")
			w := httptest.NewRecorder()
			tc.handler(w, r.WithContext(context.WithValue(ctx, chi.RouteCtxKey, route)))
			checkPDFTextError(t, w)
		})
	}
}

func TestPDFTextErrorFromRepository(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/orders", nil)
	respondError(w, r, "не удалось создать заказ", fmt.Errorf("клиент: %w", domain.ErrPDFText))
	checkPDFTextError(t, w)
}

func checkPDFTextError(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusBadRequest || strings.TrimSpace(w.Body.String()) != domain.ErrPDFText.Error() {
		t.Fatalf("ожидалась ошибка текста накладной, получено %d %q", w.Code, w.Body.String())
	}
}
