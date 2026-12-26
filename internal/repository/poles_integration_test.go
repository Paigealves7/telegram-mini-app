package repository

import (
	"errors"
	"telegram-mini-app/internal/domain"
	"testing"
)

func TestLogSalePoleCuttingAndReversal(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("INSERT INTO contractors(organization_id,name) VALUES(1,'Заказчик'),(2,'Другой')")
	a, err := r.CreateLogArrival(ctx, 1, &domain.LogArrival{SupplierID: 1, CarrierID: 1, CreatedBy: 1, TruckNumber: "А1", ArrivalDate: "2026-01-01"},
		[]domain.LogItem{{Species: "Сосна", LengthMM: 6000, DiameterMM: 240, Count: 3, VolumeM3: 1}})
	check(err)
	id := a.Items[0].ID
	stock := func(n int, v float64) {
		t.Helper()
		var count int
		var vol float64
		check(r.db.QueryRow(ctx, "SELECT remaining_count,remaining_volume_m3 FROM log_items WHERE organization_id=1 AND id=$1", id).Scan(&count, &vol))
		if count != n || vol != v {
			t.Fatalf("остаток %d шт. %v м³, ожидалось %d шт. %v м³", count, vol, n, v)
		}
	}
	sale := func(org int64, n int) (*domain.Sale, error) {
		return r.CreateSale(ctx, org, &domain.Sale{CreatedBy: 1, ContractorID: org, TruckNumber: "А2", LogItems: []domain.LogTradeItem{{LogID: id, Count: n, Price: 100.50, Species: "Подмена", VolumeM3: 999}}}, nil)
	}
	if _, err = sale(2, 1); err == nil {
		t.Fatal("списание чужого бревна")
	}
	s, err := sale(1, 1)
	check(err)
	if s.TotalPrice != 33.47 || s.TotalVolume != .333 || s.LogItems[0].Species != "Сосна" {
		t.Fatal(s)
	}
	stock(2, .667)
	if err = r.DeleteSale(ctx, 2, s.ID); err == nil {
		t.Fatal("удаление чужой продажи")
	}
	check(r.DeleteSale(ctx, 1, s.ID))
	stock(3, 1)
	op := domain.PoleOperation{LogID: id, CreatedBy: 1, LogCount: 2, Poles: []domain.Pole{{Species: "Сосна", LengthMM: 4000, Count: 3}}}
	if err = r.CreatePoleOperation(ctx, 1, &op); !errors.Is(err, ErrInvalidPole) {
		t.Fatal("невозможная нарезка", err)
	}
	stock(3, 1)
	op.Poles = []domain.Pole{{Species: "Сосна", LengthMM: 2000, Count: 3}, {Species: "Сосна", LengthMM: 3000, Count: 2}}
	if err = r.CreatePoleOperation(ctx, 2, &op); err == nil {
		t.Fatal("чужое сырьё")
	}
	check(r.CreatePoleOperation(ctx, 1, &op))
	if op.LogVolumeM3 != .667 || op.WasteMM != 0 {
		t.Fatal(op)
	}
	stock(1, .333)
	list, err := r.GetPoleOperations(ctx, 1, 20, 0, "Сосна")
	check(err)
	if len(list) != 1 || len(list[0].Poles) != 2 {
		t.Fatal(list)
	}
	if err = r.DeletePoleOperation(ctx, 2, op.ID); err == nil {
		t.Fatal("отмена чужой нарезки")
	}
	p := domain.PoleTradeItem{Species: "Сосна", LengthMM: 2000, Count: 2, Price: 120.01}
	if _, err = r.CreateSale(ctx, 2, &domain.Sale{CreatedBy: 1, ContractorID: 2, PoleItems: []domain.PoleTradeItem{p}}, nil); err == nil {
		t.Fatal("продажа чужих столбов")
	}
	s, err = r.CreateSale(ctx, 1, &domain.Sale{CreatedBy: 1, ContractorID: 1, TruckNumber: "А3", PoleItems: []domain.PoleTradeItem{p}}, nil)
	check(err)
	if s.TotalPrice != 240.02 || s.TotalVolume != 0 {
		t.Fatal(s)
	}
	if err = r.DeletePoleOperation(ctx, 1, op.ID); !errors.Is(err, ErrOperationInUse) {
		t.Fatal("отмена проданного", err)
	}
	check(r.DeleteSale(ctx, 1, s.ID))
	check(r.DeletePoleOperation(ctx, 1, op.ID))
	stock(3, 1)
	// Два клиента претендуют на последние три бревна.
	results := make(chan *domain.Sale, 2)
	for range 2 {
		go func() { s, _ := sale(1, 3); results <- s }()
	}
	a1, a2 := <-results, <-results
	if (a1 == nil) == (a2 == nil) {
		t.Fatal("двойное списание или обе продажи отклонены")
	}
	if a1 == nil {
		a1 = a2
	}
	stock(0, 0)
	check(r.DeleteSale(ctx, 1, a1.ID))
	stock(3, 1)
}

func TestMixedTimberOrderAndYield(t *testing.T) {
	ctx, r, check, _ := stockTestDB(t)
	check(r.SeedDemoData(ctx, 1, 2))
	orders, err := r.GetOrders(ctx, 1, 1, 0)
	check(err)
	summary := func() *domain.StatisticsSummary {
		s, err := r.GetStatisticsSummary(ctx, 1, "2001-01-01", "2099-12-31", true)
		check(err)
		return s
	}
	before := summary()
	logs, err := r.GetAllLogs(ctx, 1, domain.LogFilter{DiameterMM: 260}, 10, 0)
	check(err)
	id := logs[0].ID
	op := domain.PoleOperation{LogID: id, LogCount: 1, CreatedBy: 1, Poles: []domain.Pole{{Species: "Сосна", LengthMM: 2500, DiameterMM: 180, Count: 2}}}
	check(r.CreatePoleOperation(ctx, 1, &op))
	b := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{{Species: "Ель", Grade: "1", HeightMM: 50, WidthMM: 100, LengthMM: 2000, Count: 2}}}
	check(r.CreateBoardReceipt(ctx, 1, &b))
	o, err := r.CreateOrder(ctx, 1, &domain.Order{MasterID: 1, ContractorID: orders[0].ContractorID, Status: domain.OrderStatusNew,
		DeliveryPrice: 9, ExtraPrice: 1, LogItems: []domain.LogTradeItem{{LogID: id, Count: 1, Price: 1000}},
		PoleItems:     []domain.PoleTradeItem{{Species: "Сосна", LengthMM: 2500, DiameterMM: 180, Count: 2, Price: 125.05}},
		FirewoodItems: []domain.FirewoodOrderItem{{Kind: "split", VolumeM3: .1, Price: 200}}},
		[]domain.OrderItem{{BoardID: b.Boards[0].ID, Count: 1, Price: 1000}})
	check(err)
	const total = 680.10 // 390 + 250,10 + 20 + 10 + доставка и допы
	if o.TotalPrice != total || o.Readiness != 100 {
		t.Fatal(o)
	}
	_, err = r.AddPayment(ctx, 1, o.ID, 680, "", 1)
	check(err)
	done, err := r.CompleteOrder(ctx, 1, o.ID, 1)
	check(err)
	if done.TotalPrice != total {
		t.Fatal(done)
	}
	lines, err := r.GetOrderLines(ctx, 1, o.ID)
	check(err)
	kinds := map[string]bool{}
	for _, l := range lines {
		kinds[l.Kind] = true
	}
	if len(lines) != 4 || !kinds["log"] || !kinds["pole"] {
		t.Fatal(lines)
	}
	debts, err := r.GetDebts(ctx, 1)
	check(err)
	found := false
	for _, d := range debts {
		if d.OrderID == o.ID {
			found = d.Due == .1 && d.Paid == 680 && d.Total == total
		}
	}
	if !found {
		t.Fatal(debts)
	}
	_, err = r.AddPayment(ctx, 1, o.ID, .1, "", 1)
	check(err)
	pay, err := r.GetOrderPayments(ctx, 1, o.ID)
	check(err)
	if pay.PaidAmount != total || pay.TotalPrice != total {
		t.Fatal(pay)
	}
	sales, err := r.GetSales(ctx, 1, 1, 0)
	check(err)
	if len(sales[0].PoleItems) != 1 || len(sales[0].LogItems) != 1 || sales[0].TotalVolume != .5 || sales[0].TotalPrice != total {
		t.Fatal(sales)
	}
	s := summary()
	if s.TotalLogsArrivedCount != 47 || s.LogsStockCount+s.LogsSoldCount+s.LogsCutCount+s.TotalLogsSawedCount != s.TotalLogsArrivedCount {
		t.Fatalf("движение сырья не сходится: %+v", s)
	}
	if s.SawingEfficiencyPercent != before.SawingEfficiencyPercent || s.TotalLogsSawedVolume != before.TotalLogsSawedVolume || s.TotalLogsSawedCount != before.TotalLogsSawedCount || s.LogsSoldVolume != .39 || s.LogsCutVolume != .39 || s.PoleWasteMM != 1000 || s.PolesCutCount != 2 || s.PolesSoldCount != 2 || s.PolesSoldAmount != 250.1 || s.PolesStockCount != 0 || s.LogsSoldAmount != 390 {
		t.Fatalf("сводка %+v", s)
	}
	check(r.DeleteOrder(ctx, 1, o.ID))
	check(r.DeletePoleOperation(ctx, 1, op.ID))
	if s = summary(); s.LogsStockVolume != before.LogsStockVolume || s.LogsStockCount != before.LogsStockCount || s.PolesSoldAmount != 0 || s.LogsSoldCount != 0 {
		t.Fatal(s)
	}
}

func TestPolePackingReceiptAndAdjustment(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("INSERT INTO contractors(organization_id,name) VALUES (1,'Клиент')")
	o, err := r.CreateOrder(ctx, 1, catalogOrder(), nil)
	check(err)
	o, err = r.PackOrder(ctx, 1, o.ID, domain.OrderPacking{ExpectedUpdatedAt: o.UpdatedAt, PoleItem: &domain.PoleTradeItem{Species: "Ель", LengthMM: 3000, Count: 3, Price: 99.99}})
	check(err)
	if o.TotalPrice != 299.97 || o.Readiness != 0 || o.MissingCount != 3 {
		t.Fatal(o)
	}
	if _, err = r.CompleteOrder(ctx, 1, o.ID, 1); err == nil {
		t.Fatal("отгрузка с нулевого остатка")
	}
	for _, n := range []int{1, 3} {
		op := domain.PoleOperation{CreatedBy: 1, Poles: []domain.Pole{{Species: "Ель", LengthMM: 3000, Count: n}}}
		check(r.CreatePoleOperation(ctx, 1, &op))
	}
	o, err = r.PackOrder(ctx, 1, o.ID, domain.OrderPacking{ExpectedUpdatedAt: o.UpdatedAt, PoleItemID: o.PoleItems[0].ID, PackedCount: 3})
	check(err)
	if o.Readiness != 100 {
		t.Fatal(o)
	}
	_, err = r.CompleteOrder(ctx, 1, o.ID, 1)
	check(err)
	ps, err := r.GetPoles(ctx, 1)
	check(err)
	if len(ps) != 1 || ps[0].Count != 1 {
		t.Fatal(ps)
	}
	check(r.DeleteOrder(ctx, 1, o.ID))
	ps, err = r.GetPoles(ctx, 1)
	check(err)
	if len(ps) != 2 || ps[0].Count != 1 || ps[1].Count != 3 {
		t.Fatal(ps)
	}
	check(r.AdjustPole(ctx, 1, ps[1].ID, 1, 2, 3, "Брак"))
	if err = r.AdjustPole(ctx, 1, ps[1].ID, 1, 1, 3, "Двойной клик"); !errors.Is(err, ErrStockChanged) {
		t.Fatal(err)
	}
	if err = r.DeletePoleOperation(ctx, 1, ps[1].OperationID); !errors.Is(err, ErrOperationInUse) {
		t.Fatal(err)
	}
	check(r.ResetTestData(ctx, 1))
}
