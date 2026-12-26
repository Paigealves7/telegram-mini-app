package repository

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type paymentReadTracer struct{ beforeHistory func() }

func (tr paymentReadTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.Contains(q.SQL, "FROM order_payments WHERE") {
		tr.beforeHistory()
	}
	return ctx
}
func (paymentReadTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPaymentSnapshot(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("INSERT INTO contractors(organization_id,name) VALUES(1,'Клиент')")
	order := catalogOrder()
	order.DeliveryPrice = 100
	o, err := r.CreateOrder(ctx, 1, order, nil)
	check(err)
	cfg := r.db.Config()
	cfg.ConnConfig.Tracer = paymentReadTracer{func() {
		// Вторая сессия меняет сумму и вносит оплату между двумя SELECT.
		_, err := r.db.Exec(ctx, `WITH changed AS (UPDATE orders SET delivery_price=200 WHERE id=$1 RETURNING id)
			INSERT INTO order_payments(organization_id,order_id,amount,created_by) SELECT 1,id,150,1 FROM changed`, o.ID)
		check(err)
	}}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	check(err)
	defer db.Close()
	before, err := NewRepository(db).GetOrderPayments(ctx, 1, o.ID)
	check(err)
	after, err := r.GetOrderPayments(ctx, 1, o.ID)
	check(err)
	if before.TotalPrice != 100 || before.PaidAmount != 0 || len(before.Payments) != 0 ||
		after.TotalPrice != 200 || after.PaidAmount != 150 || len(after.Payments) != 1 {
		t.Fatalf("снимки оплат: %+v, %+v", before, after)
	}
}

func TestOrderAccounting(t *testing.T) {
	ctx, r, check, _ := stockTestDB(t)
	check(r.SeedDemoData(ctx, 1, 2))
	orders, err := r.GetOrders(ctx, 1, 1, 0)
	check(err)
	receipt := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{{
		Species: "Лиственница", Grade: "А", HeightMM: 25, WidthMM: 100, LengthMM: 3400, Count: 2, VolumeM3: 999,
	}}}
	check(r.CreateBoardReceipt(ctx, 1, &receipt))
	b := receipt.Boards[0]
	if b.VolumeM3 != .017 {
		t.Fatal("объём поступления не пересчитан")
	}
	wood, err := r.GetFirewoodStock(ctx, 1)
	check(err)
	item := domain.OrderItem{BoardID: b.ID, Count: 1, Price: 12345, VolumeM3: 999, Species: "Подмена"}
	o, err := r.CreateOrder(ctx, 1, &domain.Order{
		MasterID: 1, ContractorID: orders[0].ContractorID, Status: domain.OrderStatusNew,
		DeliveryPrice: .01, ExtraPrice: .02,
		FirewoodItems: []domain.FirewoodOrderItem{{Kind: "split", VolumeM3: .009, Price: 12345}},
	}, []domain.OrderItem{item, item})
	check(err)
	// 17 л делятся на 9 и 8. Две суммы по 111,105 округляются отдельно.
	const total = 321.01 // 111,11 + 98,76 + 111,11 + 0,01 + 0,02
	if o.TotalPrice != total || len(o.Items) != 2 || o.Items[0].VolumeM3 != .009 || o.Items[1].VolumeM3 != .008 {
		t.Fatalf("создание заказа: %+v", o)
	}
	for _, amount := range []float64{.001, 1.005, -1, 0} {
		if _, err := r.AddPayment(ctx, 1, o.ID, amount, "", 1); !errors.Is(err, ErrInvalidAmount) {
			t.Fatalf("неверная оплата %v: %v", amount, err)
		}
	}
	_, err = r.AddPayment(ctx, 1, o.ID, 321, "", 1)
	check(err)
	regraded := b
	regraded.Grade = "Б"
	check(r.UpdateBoard(ctx, 1, regraded, b, 1, "Пересортировка"))
	if err := r.UpdateBoard(ctx, 1, b, b, 1, "Устаревший редактор"); !errors.Is(err, ErrStockChanged) {
		t.Fatalf("изменён сорт в открытом редакторе: %v", err)
	}
	completed, err := r.CompleteOrder(ctx, 1, o.ID, 1)
	check(err)
	if completed.TotalPrice != total {
		t.Fatalf("завершение: %+v", completed)
	}
	if err := r.UpdateBoard(ctx, 1, b, regraded, 1, "Устаревший редактор"); !errors.Is(err, ErrStockChanged) {
		t.Fatalf("перезапись продажи досок: %v", err)
	}
	if err := r.SetFirewoodStock(ctx, 1, *wood, *wood, 1, "Устаревший редактор"); !errors.Is(err, ErrStockChanged) {
		t.Fatalf("перезапись продажи дров: %v", err)
	}
	after, err := r.GetFirewoodStock(ctx, 1)
	check(err)
	if domain.Litres(wood.SplitM3)-domain.Litres(after.SplitM3) != 9 {
		t.Fatal("неверный расход дров")
	}
	orders, err = r.GetOrders(ctx, 1, 1, 0)
	check(err)
	if orders[0].ID != o.ID || orders[0].TotalPrice != total || orders[0].PaidAmount != 321 || orders[0].Items[0].Grade != "А" {
		t.Fatalf("список заказов: %+v", orders)
	}
	sales, err := r.GetSales(ctx, 1, 1, 0)
	check(err)
	s := sales[0]
	if s.OrderID == nil || *s.OrderID != o.ID || s.TotalPrice != total || s.TotalVolume != .026 ||
		len(s.Items) != 1 || s.Items[0].Grade != "А" || s.Items[0].VolumeM3 != .017 || s.Items[0].Count != 2 ||
		s.Items[0].LineTotal == nil || *s.Items[0].LineTotal != 209.87 ||
		len(s.FirewoodItems) != 1 || s.FirewoodItems[0] != o.FirewoodItems[0] {
		t.Fatalf("журнал продаж: %+v", s)
	}
	lines, err := r.GetOrderLines(ctx, 1, o.ID)
	check(err)
	if len(lines) != 2 || lines[0].Species != b.Species || lines[0].PositionNumber != b.PositionNumber ||
		lines[0].Grade != "А" || lines[0].VolumeM3 != .017 || lines[0].Count != 2 || lines[1].FirewoodKind != "split" ||
		lines[0].LineTotal == nil || *lines[0].LineTotal != 209.87 {
		t.Fatalf("строки накладной: %+v", lines)
	}
	debts, err := r.GetDebts(ctx, 1)
	check(err)
	found := false
	for _, d := range debts {
		if d.OrderID == o.ID {
			found = d.Total == total && d.Paid == 321 && d.Due == .01
		}
	}
	if !found {
		t.Fatalf("не найден долг в одну копейку: %+v", debts)
	}
	if _, err := r.AddPayment(ctx, 1, o.ID, .02, "", 1); !errors.Is(err, ErrPaymentTooLarge) {
		t.Fatalf("переплата: %v", err)
	}
	_, err = r.AddPayment(ctx, 1, o.ID, .01, "", 1)
	check(err)
	p, err := r.GetOrderPayments(ctx, 1, o.ID)
	check(err)
	if p.TotalPrice != total || p.PaidAmount != total || len(p.Payments) != 2 {
		t.Fatalf("оплаты: %+v", p)
	}
}

func TestOrderStockConflictAndCancellation(t *testing.T) {
	ctx, r, check, _ := stockTestDB(t)
	check(r.SeedDemoData(ctx, 1, 2))
	orders, err := r.GetOrders(ctx, 1, 1, 0)
	check(err)
	o := orders[0]
	boards, err := r.GetAllBoards(ctx, 1, domain.BoardFilter{}, 20, 0)
	check(err)
	for _, b := range boards {
		// Последняя строка расходится при достаточном количестве. Первая должна откатиться.
		if b.ID == o.Items[1].BoardID {
			// Имитируем остаток с объёмом, записанным до геометрической корректировки.
			_, err := r.db.Exec(ctx, "UPDATE boards SET volume_m3=$1 WHERE organization_id=$2 AND id=$3", .45, 1, b.ID)
			check(err)
		}
	}
	if _, err := r.CompleteOrder(ctx, 1, o.ID, 1); !errors.Is(err, ErrStockChanged) {
		t.Fatalf("завершение при расхождении: %v", err)
	}
	sales, err := r.GetSales(ctx, 1, 10, 0)
	check(err)
	current, err := r.GetOrderByID(ctx, 1, o.ID)
	check(err)
	if len(sales) != 1 || current.Status != o.Status {
		t.Fatal("при конфликте изменился статус или появилась продажа")
	}
	for _, b := range boards {
		if b.ID == o.Items[0].BoardID {
			check(r.UpdateBoard(ctx, 1, b, b, 1, "Проверка отката"))
		}
	}
	check(r.UpdateOrderStatus(ctx, 1, o.ID, domain.OrderStatusCanceled))
	if _, err := r.GetOrderLines(ctx, 1, o.ID); !errors.Is(err, ErrOrderCanceledPDF) {
		t.Fatalf("накладная отменённого заказа: %v", err)
	}
}

func TestEdgedBoardAdjustmentUsesGeometry(t *testing.T) {
	ctx, r, check, _ := stockTestDB(t)
	check(r.SeedDemoData(ctx, 1, 2))
	receipt := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{{
		Species: "Лиственница", Grade: "А", HeightMM: 25, WidthMM: 100, LengthMM: 3400, Count: 2,
	}}}
	check(r.CreateBoardReceipt(ctx, 1, &receipt))
	expected := receipt.Boards[0]
	// Старый клиент передаёт объём, но опускает вид доски в обоих объектах.
	expected.BoardType, expected.VolumeM3 = "", .018
	_, err := r.db.Exec(ctx, "UPDATE boards SET volume_m3=$1 WHERE organization_id=$2 AND id=$3", expected.VolumeM3, 1, expected.ID)
	check(err)
	changed := expected
	changed.VolumeM3 = 123
	check(r.UpdateBoard(ctx, 1, changed, expected, 1, "Инвентаризация"))
	var boardType string
	var volume float64
	check(r.db.QueryRow(ctx, "SELECT board_type, volume_m3 FROM boards WHERE organization_id=$1 AND id=$2", 1, expected.ID).
		Scan(&boardType, &volume))
	if boardType != domain.BoardTypeEdged || volume != .017 {
		t.Fatalf("остаток после корректировки: %s, %v м³", boardType, volume)
	}

	loss, err := r.AdjustStock(ctx, 1, "board", expected.ID, 1, "loss", "", 1)
	check(err)
	if *loss.AfterCount != 1 || *loss.AfterVolume != .009 {
		t.Fatalf("остаток после списания: %d шт, %v м³", *loss.AfterCount, *loss.AfterVolume)
	}
	surplus, err := r.AdjustStock(ctx, 1, "board", expected.ID, 1, "surplus", "", 1, 123)
	check(err)
	if *surplus.AfterCount != 2 || *surplus.AfterVolume != .017 {
		t.Fatalf("остаток после излишка: %d шт, %v м³", *surplus.AfterCount, *surplus.AfterVolume)
	}
}

func TestBoardSnapshotsMigration(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	check(r.SeedDemoData(ctx, 1, 2))
	migrate := func(name string) {
		sql, err := os.ReadFile("../../migrations/" + name + ".sql")
		check(err)
		exec(string(sql))
	}
	migrate("000021_board_catalog.down")
	migrate("000019_board_snapshots.down")
	migrate("000019_board_snapshots.down")
	exec("UPDATE boards SET volume_m3=0 WHERE organization_id=1 AND position_number=1")
	migrate("000019_board_snapshots.up")
	exec("UPDATE boards SET grade='новый' WHERE organization_id=1")
	migrate("000019_board_snapshots.up")
	migrate("000021_board_catalog.up")
	sales, err := r.GetSales(ctx, 1, 10, 0)
	check(err)
	lines, err := r.GetOrderLines(ctx, 1, *sales[0].OrderID)
	check(err)
	if lines[0].Grade != "1" || sales[0].Items[0].Grade != "1" {
		t.Fatal("миграция перезаписала снимки досок")
	}
	var volume float64
	check(r.db.QueryRow(ctx, "SELECT volume_m3 FROM boards WHERE organization_id=1 AND position_number=1").Scan(&volume))
	if volume != 1.35 {
		t.Fatalf("восстановленный остаток: %v", volume)
	}
	if _, err := r.db.Exec(ctx, "UPDATE boards SET volume_m3=0 WHERE id=$1", lines[0].BoardID); err == nil {
		t.Fatal("разрешены штуки без объёма")
	}
}

func TestConcurrentAccountingWrites(t *testing.T) {
	ctx, r, check, _ := stockTestDB(t)
	check(r.SeedDemoData(ctx, 1, 2))
	// Два клиента открыли одну версию данных. Пройти может только одна запись.
	race := func(conflict error, write func(int) error) {
		t.Helper()
		start, results := make(chan struct{}), make(chan error, 2)
		for i := range 2 {
			go func() {
				<-start
				results <- write(i)
			}()
		}
		close(start)
		a, b := <-results, <-results
		if !((a == nil && errors.Is(b, conflict)) || (b == nil && errors.Is(a, conflict))) {
			t.Fatalf("ожидалась одна запись и один конфликт %v, результаты: %v, %v", conflict, a, b)
		}
	}
	boards, err := r.GetAllBoards(ctx, 1, domain.BoardFilter{}, 1, 0)
	check(err)
	race(ErrStockChanged, func(i int) error {
		b := boards[0]
		b.Count = 1 + i
		b.VolumeM3 = domain.M3(int64(45 * b.Count))
		return r.UpdateBoard(ctx, 1, b, boards[0], 1, "Пересчёт")
	})
	wood, err := r.GetFirewoodStock(ctx, 1)
	check(err)
	race(ErrStockChanged, func(i int) error {
		target := *wood
		target.SplitM3 = float64(i + 1)
		return r.SetFirewoodStock(ctx, 1, target, *wood, 1, "Пересчёт")
	})
	orders, err := r.GetOrders(ctx, 1, 1, 0)
	check(err)
	o := orders[0]
	race(ErrPaymentTooLarge, func(_ int) error {
		_, err := r.AddPayment(ctx, 1, o.ID, o.TotalPrice, "", 1)
		return err
	})
	p, err := r.GetOrderPayments(ctx, 1, o.ID)
	check(err)
	if len(p.Payments) != 1 || p.TotalPrice != p.PaidAmount {
		t.Fatalf("конкурентная оплата: %+v", p)
	}
}
