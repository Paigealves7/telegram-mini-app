package repository

import (
	"errors"
	"os"
	"strings"
	"testing"

	"telegram-mini-app/internal/domain"
)

func TestEmptyOrderPackingAndIndependentSale(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("INSERT INTO contractors(organization_id,name) VALUES (1,'Клиент'), (1,'Другой клиент')")
	o, err := r.CreateOrder(ctx, 1, catalogOrder(), nil)
	check(err)
	if o.Readiness != 0 || o.TotalPrice != 0 || len(o.Items) != 0 {
		t.Fatalf("пустой заказ: %+v", o)
	}
	if _, err = r.CompleteOrder(ctx, 1, o.ID, 1); !errors.Is(err, ErrOrderEmpty) {
		t.Fatalf("отгрузка пустого заказа: %v", err)
	}
	b := domain.Board{BoardType: "edged", Species: "Сосна", Grade: "1", HeightMM: 50, WidthMM: 150, LengthMM: 6000, Count: 100}
	receipt := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{b}}
	check(r.CreateBoardReceipt(ctx, 1, &receipt))
	id := receipt.Boards[0].ID
	req := domain.OrderPacking{ExpectedUpdatedAt: o.UpdatedAt, Price: 1000, Picks: []domain.BoardPick{{BoardID: id, Count: 100, VolumeM3: 999}}}
	if _, err = r.PackOrder(ctx, 2, o.ID, req); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("комплектация чужого заказа: %v", err)
	}
	// Два мастера открыли один пустой заказ. Нельзя создать дубликат строки.
	start, results := make(chan struct{}), make(chan error, 2)
	for range 2 {
		go func() { <-start; _, err := r.PackOrder(ctx, 1, o.ID, req); results <- err }()
	}
	close(start)
	a, c := <-results, <-results
	if (a == nil) == (c == nil) {
		t.Fatalf("конкурентное добавление: %v, %v", a, c)
	}
	list := func() domain.Order {
		t.Helper()
		orders, err := r.GetOrders(ctx, 1, 10, 0)
		check(err)
		if len(orders) != 1 || len(orders[0].Items) != 1 {
			t.Fatalf("состав: %+v", orders)
		}
		return orders[0]
	}
	packed := list()
	if packed.TotalPrice != 4500 || packed.Readiness != 100 || packed.Items[0].ReadyCount != 100 {
		t.Fatalf("комплектация: %+v", packed)
	}
	// Доски, уже указанные как собранные, по-прежнему можно продать напрямую.
	_, err = r.CreateSale(ctx, 1, &domain.Sale{CreatedBy: 1, ContractorID: 2, TruckNumber: "А123"}, []domain.SaleItem{{BoardID: id, Count: 46, Price: 1200}})
	check(err)
	short := list()
	if short.Readiness != 54 || short.MissingCount != 46 || short.MissingPositions != 1 || short.Items[0].PackedCount != 100 || short.Items[0].ReadyCount != 54 {
		t.Fatalf("дефицит: %+v", short)
	}
	if _, err = r.CompleteOrder(ctx, 1, o.ID, 1); !errors.Is(err, ErrStockChanged) || !strings.Contains(err.Error(), "46") || !strings.Contains(err.Error(), b.Species) {
		t.Fatalf("неинформативная ошибка: %v", err)
	}
	b.Count = 46
	check(r.CreateBoardReceipt(ctx, 1, &domain.BoardReceipt{UserID: 1, Boards: []domain.Board{b}}))
	_, err = r.CompleteOrder(ctx, 1, o.ID, 1)
	check(err)
	if _, err = r.PackOrder(ctx, 1, o.ID, domain.OrderPacking{ItemID: packed.Items[0].ID}); !errors.Is(err, ErrOrderClosed) {
		t.Fatalf("изменён завершённый заказ: %v", err)
	}
	if done := list(); done.Readiness != 100 || done.MissingCount != 0 {
		t.Fatalf("отгруженный заказ: %+v", done)
	}
}

func TestUnedgedPackingMeasurementsAndPrepayment(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("INSERT INTO contractors(organization_id,name) VALUES (1,'Клиент'); UPDATE organization_members SET role='manager' WHERE organization_id=2")
	b := domain.Board{BoardType: "unedged", Species: "Ель", Grade: "1", HeightMM: 30, LengthMM: 6000, Count: 2, VolumeM3: .09}
	add := func(org int64, v float64) int64 {
		t.Helper()
		board := b
		board.VolumeM3 = v
		receipt := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{board}}
		check(r.CreateBoardReceipt(ctx, org, &receipt))
		return receipt.Boards[0].ID
	}
	foreign := add(2, .2)
	plan := []domain.OrderItem{catalogItem(b, 4, 1000)}
	empty, err := r.CreateOrder(ctx, 1, catalogOrder(), plan)
	check(err)
	if empty.TotalPrice != 0 || empty.Items[0].VolumeM3 != 0 || empty.MissingCount != 4 || empty.Readiness != 0 {
		t.Fatalf("заказ до замера: %+v", empty)
	}
	first := add(1, .09)
	partial, err := r.CreateOrder(ctx, 1, catalogOrder(), plan)
	check(err)
	if partial.TotalPrice != 90 || partial.Readiness != 50 || partial.Items[0].PackedCount != 2 {
		t.Fatalf("частичный замер: %+v", partial)
	}
	_, err = r.AddPayment(ctx, 1, partial.ID, 85, "аванс", 1)
	check(err)
	second, third := add(1, .03), add(1, .04)
	migration, err := os.ReadFile("../../migrations/000023_order_packing.up.sql")
	check(err)
	exec(string(migration))
	orders, err := r.GetOrders(ctx, 1, 10, 0)
	check(err)
	if len(orders) != 2 || orders[0].Readiness != 50 || orders[1].Readiness != 0 {
		t.Fatalf("приход или миграция изменили комплектацию: %+v", orders)
	}
	if _, err = r.CompleteOrder(ctx, 1, partial.ID, 1); !errors.Is(err, ErrStockChanged) {
		t.Fatalf("отгрузка без ручной комплектации: %v", err)
	}
	req := domain.OrderPacking{ItemID: partial.Items[0].ID, Price: 1, Picks: []domain.BoardPick{{BoardID: foreign, Count: 2}}}
	if _, err = r.PackOrder(ctx, 1, partial.ID, req); err == nil {
		t.Fatal("добавлена партия чужой лесопилки")
	}
	req.Picks = []domain.BoardPick{{BoardID: second, Count: 2, VolumeM3: 999}, {BoardID: third, Count: 2, VolumeM3: 555}}
	if _, err = r.PackOrder(ctx, 1, empty.ID, req); err == nil {
		t.Fatal("изменена строка другого заказа")
	}
	result, err := r.PackOrder(ctx, 1, partial.ID, req)
	check(err)
	if result.TotalPrice != 70 || result.PaidAmount != 85 || result.Readiness != 100 || result.Items[0].VolumeM3 != .07 || len(result.Items[0].Picks) != 2 {
		t.Fatalf("фактический замер: %+v", result)
	}
	_, err = r.CompleteOrder(ctx, 1, partial.ID, 1)
	check(err)
	payments, err := r.GetOrderPayments(ctx, 1, partial.ID)
	check(err)
	if payments.PaidAmount != 85 || payments.TotalPrice != 70 || len(payments.Payments) != 1 {
		t.Fatalf("аванс: %+v", payments)
	}
	debts, err := r.GetDebts(ctx, 1)
	check(err)
	if len(debts) != 0 {
		t.Fatalf("переплата попала в долги: %+v", debts)
	}
	stock, err := r.GetAllBoards(ctx, 1, domain.BoardFilter{}, 10, 0)
	check(err)
	if len(stock) != 1 || stock[0].ID != first || stock[0].VolumeM3 != .09 {
		t.Fatalf("списание не по выбранным партиям: %+v", stock)
	}
}

func TestPackedOrderConcurrentDirectSale(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("INSERT INTO contractors(organization_id,name) VALUES (1,'Первый клиент'),(1,'Второй клиент')")
	b := domain.Board{BoardType: "edged", Species: "Ель", Grade: "2", HeightMM: 50, WidthMM: 150, LengthMM: 6000, Count: 4}
	receipt := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{b}}
	check(r.CreateBoardReceipt(ctx, 1, &receipt))
	order, err := r.CreateOrder(ctx, 1, catalogOrder(), []domain.OrderItem{catalogItem(b, 3, 1000)})
	check(err)
	start := make(chan struct{})
	saleResult, completionResult := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		_, err := r.CreateSale(ctx, 1, &domain.Sale{CreatedBy: 1, ContractorID: 2, TruckNumber: "А123"}, []domain.SaleItem{{BoardID: receipt.Boards[0].ID, Count: 3, Price: 1500}})
		saleResult <- err
	}()
	go func() {
		<-start
		_, err := r.CompleteOrder(ctx, 1, order.ID, 1)
		completionResult <- err
	}()
	close(start)
	saleErr, completionErr := <-saleResult, <-completionResult
	if saleErr == nil {
		if !errors.Is(completionErr, ErrStockChanged) {
			t.Fatalf("повторное списание заказа: %v", completionErr)
		}
		current, err := r.GetOrderByID(ctx, 1, order.ID)
		check(err)
		if current.MissingCount != 2 || current.Status != domain.OrderStatusNew {
			t.Fatalf("после прямой продажи: %+v", current)
		}
	} else {
		check(completionErr)
		if !errors.Is(saleErr, ErrInsufficientStock) {
			t.Fatalf("прямая продажа после завершения заказа: %v", saleErr)
		}
	}
	stock, err := r.GetAllBoards(ctx, 1, domain.BoardFilter{}, 10, 0)
	check(err)
	if len(stock) != 1 || stock[0].Count != 1 || stock[0].VolumeM3 != .045 {
		t.Fatalf("двойное списание: %+v", stock)
	}
}
