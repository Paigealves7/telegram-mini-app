package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBoardItemInput(t *testing.T) {
	var req CreateOrderRequest
	err := json.Unmarshal([]byte(`{"contractor_id":1,"items":[
		{"board_id":3,"count":4,"price":12345,"grade":"подмена","height_mm":-1,"species":"☀","board_type":"чужой","volume_m3":"не читать","line_total":-1},
		{"board_type":"edged","species":"Ель","grade":"1","height_mm":25,"width_mm":150,"length_mm":6000,"count":320,"price":100.01},
		{"board_type":"unedged","species":"Берёза","height_mm":30,"length_mm":4000,"count":1,"price":0}
	]}`), &req)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if !validateBoardItems(w, req.Items) {
		t.Fatal(w.Body.String())
	}
	if err := Validate.Struct(req); err != nil {
		t.Fatal(err)
	}
	if req.Items[0] != (boardItemRequest{BoardID: 3, Count: 4, Price: 12345}) ||
		req.Items[1].Count != 320 || req.Items[2].WidthMM != 0 {
		t.Fatalf("неверный разбор позиций: %+v", req.Items)
	}
}

func TestDirectSaleRequiresConfirmedTotal(t *testing.T) {
	var sales SalesHandler
	for _, field := range []string{"", `,"expected_total":-1`, `,"expected_total":1.005`} {
		body := `{"contractor_id":1,"truck_number":"А123","items":[{"board_id":1,"count":1,"price":100}]` + field + "}"
		r := httptest.NewRequest("POST", "/sales", strings.NewReader(body))
		ctx := context.WithValue(r.Context(), UserContextKey, &Claims{UserID: 1, OrganizationID: 1})
		w := httptest.NewRecorder()
		sales.CreateSale(w, r.WithContext(ctx))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "подтверждённую сумму") {
			t.Fatalf("%s: %d %q", field, w.Code, w.Body.String())
		}
	}
}

func TestBoardItemRejectedBeforeDB(t *testing.T) {
	var orders OrderHandler
	var sales SalesHandler
	for path, handler := range map[string]http.HandlerFunc{"/orders": orders.CreateOrder, "/sales": sales.CreateSale} {
		for _, bad := range []string{
			`"board_id":-1,"count":1`,
			`"board_id":1,"count":0`,
			`"board_id":1,"count":1,"price":1.005`,
			`"count":1`,
			`"board_type":"edged","species":"Ель","height_mm":25,"width_mm":0,"length_mm":6000,"count":1`,
			`"board_type":"unedged","species":"Ель","height_mm":25,"width_mm":-1,"length_mm":6000,"count":1`,
			`"board_type":"unedged","species":"  ","height_mm":25,"length_mm":6000,"count":1`,
			`"board_type":"unedged","species":"Ель","height_mm":25,"length_mm":6000,"count":2147483648`,
		} {
			r := httptest.NewRequest("POST", path, strings.NewReader(`{"contractor_id":1,"truck_number":"А123","items":[{`+bad+`}]}`))
			ctx := context.WithValue(r.Context(), UserContextKey, &Claims{UserID: 1, OrganizationID: 1})
			w := httptest.NewRecorder()
			handler(w, r.WithContext(ctx))
			if w.Code != http.StatusBadRequest || w.Body.Len() == 0 {
				t.Errorf("%s %s: %d %q", path, bad, w.Code, w.Body.String())
			}
		}
	}
}
