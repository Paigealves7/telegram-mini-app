package repository

import (
	"errors"
	"testing"

	"telegram-mini-app/internal/domain"
)

func TestRefreshLogPackingAfterCompetingSale(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("INSERT INTO contractors(organization_id,name) VALUES(1,'Заказчик')")
	a, err := r.CreateLogArrival(ctx, 1, &domain.LogArrival{SupplierID: 1, CarrierID: 1, CreatedBy: 1, TruckNumber: "А1", ArrivalDate: "2026-01-01"},
		[]domain.LogItem{{Species: "Сосна", LengthMM: 6000, DiameterMM: 240, Count: 3, VolumeM3: 1}})
	check(err)
	item := domain.LogTradeItem{LogID: a.Items[0].ID, Count: 1, Price: 1000}
	o, err := r.CreateOrder(ctx, 1, &domain.Order{MasterID: 1, ContractorID: 1, Status: domain.OrderStatusNew}, nil)
	check(err)
	o, err = r.PackOrder(ctx, 1, o.ID, domain.OrderPacking{LogItem: &item, ExpectedUpdatedAt: o.UpdatedAt})
	check(err)
	if len(o.LogItems) != 1 || o.TotalPrice != 333 || o.Readiness != 100 {
		t.Fatal(o)
	}
	_, err = r.AddPayment(ctx, 1, o.ID, 200, "Аванс", 1)
	check(err)
	preview := 333.01
	s, err := r.CreateSale(ctx, 1, &domain.Sale{ExpectedTotal: &preview, CreatedBy: 1, ContractorID: 1, TruckNumber: "А2", LogItems: []domain.LogTradeItem{item}}, nil)
	check(err)
	expected := 333.98
	_, err = r.CreateSale(ctx, 1, &domain.Sale{CreatedBy: 1, ContractorID: 1, TruckNumber: "А3", LogItems: []domain.LogTradeItem{item}, ExpectedTotal: &expected}, nil)
	if !errors.Is(err, ErrStockChanged) {
		t.Fatalf("продажа с расхождением в две копейки: %v", err)
	}
	// Из остатка 0,667 м³ / 2 шт. за следующую штуку пойдёт уже 334 литра.
	if _, err = r.CompleteOrder(ctx, 1, o.ID, 1); !errors.Is(err, ErrStockChanged) {
		t.Fatal(err)
	}
	o, err = r.GetOrderByID(ctx, 1, o.ID)
	check(err)
	if o.Readiness != 0 || o.TotalPrice != 333 {
		t.Fatal(o)
	}
	item.ID = o.LogItems[0].ID + 1
	if _, err = r.PackOrder(ctx, 1, o.ID, domain.OrderPacking{LogItem: &item}); !errors.Is(err, ErrOrderNotFound) {
		t.Fatal(err)
	}
	item.ID = o.LogItems[0].ID
	item.VolumeM3 = 123
	req := domain.OrderPacking{LogItem: &item, ExpectedUpdatedAt: o.UpdatedAt}
	o, err = r.PackOrder(ctx, 1, o.ID, req)
	check(err)
	if len(o.LogItems) != 1 || o.LogItems[0].ID != item.ID || o.LogItems[0].VolumeM3 != .334 || o.TotalPrice != 334 || o.PaidAmount != 200 || o.Readiness != 100 {
		t.Fatal(o)
	}
	if _, err = r.PackOrder(ctx, 1, o.ID, req); !errors.Is(err, ErrStockChanged) {
		t.Fatal(err)
	}
	if _, err = r.CompleteOrder(ctx, 1, o.ID, 1, req.ExpectedUpdatedAt); !errors.Is(err, ErrOrderChanged) {
		t.Fatalf("завершение по старой версии: %v", err)
	}
	_, err = r.CompleteOrder(ctx, 1, o.ID, 1, o.UpdatedAt)
	check(err)
	check(r.DeleteOrder(ctx, 1, o.ID))
	check(r.DeleteSale(ctx, 1, s.ID))
	var n int
	var v float64
	check(r.db.QueryRow(ctx, "SELECT remaining_count,remaining_volume_m3 FROM log_items WHERE organization_id=1 AND id=$1", item.LogID).Scan(&n, &v))
	if n != 3 || v != 1 {
		t.Fatal(n, v)
	}
}
