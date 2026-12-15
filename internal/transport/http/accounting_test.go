package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
	"telegram-mini-app/internal/service"

	"github.com/go-chi/chi/v5"
)

func TestPaymentPrecision(t *testing.T) {
	for raw, want := range map[string]float64{"0.01": 0.01, "1e-2": 0.01, "111.11": 111.11, "1000000000": 1e9} {
		if got, ok := paymentAmount(json.RawMessage(raw)); !ok || got != want {
			t.Errorf("оплата %s: получено %v, %v", raw, got, ok)
		}
	}
	h := &PaymentHandler{}
	for _, raw := range []string{"0", "-1", "0.001", "0.005", "1.230", "1.004", "12e-3", "1000000.00000000001", "null", `"1.23"`} {
		r := httptest.NewRequest("POST", "/orders/1/payments", strings.NewReader(`{"amount":`+raw+`}`))
		ctx := context.WithValue(r.Context(), UserContextKey, &Claims{UserID: 1, OrganizationID: 1})
		route := chi.NewRouteContext()
		route.URLParams.Add("id", "1")
		w := httptest.NewRecorder()
		h.Add(w, r.WithContext(context.WithValue(ctx, chi.RouteCtxKey, route)))
		if w.Code != http.StatusBadRequest {
			t.Errorf("оплата %s: код %d, ожидался 400", raw, w.Code)
		}
	}
}

type canceledPDFStore struct {
	*repository.Repository
	order domain.Order
}

func (s canceledPDFStore) GetOrderByID(_ context.Context, orgID, orderID int64) (*domain.Order, error) {
	if orgID != 1 || orderID != s.order.ID {
		return nil, repository.ErrOrderNotFound
	}
	return &s.order, nil
}

func TestCanceledOrderPDF(t *testing.T) {
	t.Setenv("PDF_SEND_ENABLED", "true")
	store := canceledPDFStore{order: domain.Order{ID: 7, Status: domain.OrderStatusCanceled, CreatedAt: time.Now()}}
	pdf := service.NewPDFService(store, "pdf-test")
	token := pdf.SignLink(1, store.order.ID, store.order.CreatedAt, time.Minute)
	h := &OrderHandler{pdfService: pdf}
	for _, tc := range []struct {
		method, path string
		handler      http.HandlerFunc
	}{
		{"GET", "/orders/7/pdf", h.DownloadPDF},
		{"POST", "/orders/7/pdf/link", h.PDFLink},
		{"POST", "/orders/7/pdf/send", h.PDFSend},
		{"GET", "/files/pdf/" + token + "/order.pdf", h.ServePDF},
		{"HEAD", "/files/pdf/" + token + "/order.pdf", h.ServePDF},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		ctx := context.WithValue(r.Context(), UserContextKey, &Claims{UserID: 1, OrganizationID: 1})
		route := chi.NewRouteContext()
		route.URLParams.Add("id", "7")
		route.URLParams.Add("token", token)
		w := httptest.NewRecorder()
		tc.handler(w, r.WithContext(context.WithValue(ctx, chi.RouteCtxKey, route)))
		if w.Code != http.StatusConflict || w.Header().Get("Content-Type") == "application/pdf" {
			t.Errorf("%s %s: код %d, ожидался запрет выдачи накладной", tc.method, tc.path, w.Code)
		}
	}
}
