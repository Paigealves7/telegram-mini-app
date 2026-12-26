package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestPackOrderRejectsInvalidRequest(t *testing.T) {
	router := chi.NewRouter()
	router.Put("/orders/{id}/items", (&OrderHandler{}).PackOrder)
	for _, body := range []string{
		`{"item_id":1}`, // пропущенное поле не должно сбрасывать комплектацию
		`{"item_id":1,"picks":null}`,
		`{"item_id":0,"picks":[]}`,
		`{"item_id":-1,"picks":[]}`,
		`{"item_id":1,"picks":[{"board_id":3,"count":-1}]}`,
		`{"item_id":1,"picks":[{"count":3}]}`,
		`{"price":-1,"picks":[{"board_id":3,"count":2}]}`,
		`{"item_id":1,"picks":[],"expected_updated_at":"вчера"}`,
		`{"pole_item_id":1}`,
		`{"pole_item_id":1,"packed_count":null}`,
		`{"pole_item_id":1,"packed_count":-1}`,
		`{"pole_item_id":1,"packed_count":2,"picks":[]}`,
		`{"pole_item":{"species":"Ель","length_mm":3000,"count":3,"price":0.001}}`,
		`{"log_item":{"log_id":3,"count":0,"price":100}}`,
		`{"firewood_item":{"kind":"split","volume_m3":-1,"price":100}}`,
	} {
		r := httptest.NewRequest(http.MethodPut, "/orders/1/items", strings.NewReader(body))
		ctx := context.WithValue(r.Context(), UserContextKey, &Claims{OrganizationID: 1, UserID: 1})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r.WithContext(ctx))
		if w.Code != http.StatusBadRequest {
			t.Errorf("комплектация %s: ожидался отказ, получен код %d", body, w.Code)
		}
	}
}
