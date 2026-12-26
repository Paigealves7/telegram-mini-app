package repository

import (
	"errors"
	"os"
	"testing"

	"telegram-mini-app/internal/domain"
)

func catalogOrder() *domain.Order {
	return &domain.Order{MasterID: 1, ContractorID: 1, Status: domain.OrderStatusNew}
}

func catalogItem(b domain.Board, count int, price float64) domain.OrderItem {
	return domain.OrderItem{
		BoardType: b.BoardType, Species: b.Species, Grade: b.Grade,
		HeightMM: b.HeightMM, WidthMM: b.WidthMM, LengthMM: b.LengthMM,
		Count: count, Price: price, VolumeM3: 999, // клиент не задаёт кубатуру
	}
}

func TestCatalogPieceSawingFIFO(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec(`INSERT INTO contractors(organization_id,name) VALUES (1,'Клиент');
		UPDATE organization_members SET role='manager' WHERE organization_id=2`)
	const date = "2024-03-01"
	const pieces = 101
	// У другой лесопилки такая же спецификация и более ранний ID.
	b := domain.Board{BoardType: "edged", Species: "Ель", Grade: "1", HeightMM: 25, WidthMM: 100, LengthMM: 3400, Count: 1}
	foreign := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{b}}
	check(r.CreateBoardReceipt(ctx, 2, &foreign))
	arr, err := r.CreateLogArrival(ctx, 1, &domain.LogArrival{
		SupplierID: 1, CarrierID: 1, ArrivalDate: date, CreatedBy: 1, TruckNumber: "А123",
	}, []domain.LogItem{{Species: b.Species, LengthMM: 3400, DiameterMM: 100, Count: pieces, VolumeM3: 3.03}})
	check(err)
	var first int64
	for i := range pieces {
		op, err := r.CreateSawingOperation(ctx, 1, &domain.SawingOperation{WorkerID: 1, Date: date},
			[]domain.SawedLog{{LogID: &arr.Items[0].ID, Count: 1}}, []domain.Board{b})
		check(err)
		if i == 0 {
			first = op.ID
		}
	}
	b.Count = 9
	receipt := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{b}}
	check(r.CreateBoardReceipt(ctx, 1, &receipt))
	plan, err := r.CreateOrder(ctx, 1, catalogOrder(), []domain.OrderItem{catalogItem(b, 111, 1000)})
	check(err)
	if plan.MissingCount != 1 || plan.Items[0].PackedCount != 110 || plan.Readiness >= 100 {
		t.Fatalf("в доступный остаток попала доска другой организации: %+v", plan)
	}
	// 104 × 8,5 л = 884 л. В первых 101 партиях по 9 л физического остатка.
	item := catalogItem(b, 104, 1000.09)
	o, err := r.CreateOrder(ctx, 1, catalogOrder(), []domain.OrderItem{item})
	check(err)
	if len(o.Items) != 1 || o.Items[0].BoardID != 0 || o.Items[0].VolumeM3 != .884 || o.TotalPrice != 884.08 {
		t.Fatalf("заказ по общей геометрии: %+v", o)
	}
	verifyStock := func(org int64, positions, count int, volume float64) {
		t.Helper()
		var n, qty int
		var v float64
		check(r.db.QueryRow(ctx, `SELECT COUNT(*) FILTER(WHERE count>0),SUM(count),SUM(volume_m3)
			FROM boards WHERE organization_id=$1`, org).Scan(&n, &qty, &v))
		if n != positions || qty != count || v != volume {
			t.Fatalf("организация %d, партий %d, остаток %d шт / %v м³", org, n, qty, v)
		}
	}
	verifyStock(1, 102, 110, .986)
	if items, err := r.GetOrderItems(ctx, 2, o.ID); err != nil || len(items) != 0 {
		t.Fatalf("виден состав чужого заказа: %v, %v", items, err)
	}
	if _, err := r.CompleteOrder(ctx, 2, o.ID, 1); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("отгрузка заказа другой организации: %v", err)
	}
	_, err = r.CompleteOrder(ctx, 1, o.ID, 1)
	check(err)
	verifyStock(1, 1, 6, .051)
	verifyStock(2, 1, 1, .009)
	var parts, empty int
	var sold, stock, amount float64
	check(r.db.QueryRow(ctx, `SELECT COUNT(*),COUNT(*) FILTER (WHERE b.count=0 AND b.volume_m3=0),
			SUM(s.volume_m3), SUM(s.stock_volume_m3), SUM(s.line_total)
		FROM sale_boards s JOIN boards b ON b.organization_id=s.organization_id AND b.id=s.board_id
		WHERE s.organization_id=1`).Scan(&parts, &empty, &sold, &stock, &amount))
	if parts != 102 || empty != pieces || sold != .884 || stock != .935 || amount != o.TotalPrice {
		t.Fatalf("части продажи: %d, обнулено %d, продано %v, снято %v, сумма %v", parts, empty, sold, stock, amount)
	}
	lines, err := r.GetOrderLines(ctx, 1, o.ID)
	check(err)
	if len(lines) != 1 || lines[0].Count != 104 || lines[0].VolumeM3 != .884 || lines[0].LineTotal == nil || *lines[0].LineTotal != o.TotalPrice {
		t.Fatalf("объединённая накладная: %+v", lines)
	}
	sales, err := r.GetSales(ctx, 1, 10, 0)
	check(err)
	if len(sales) != 1 || len(sales[0].Items) != 1 || sales[0].Items[0].Count != 104 ||
		sales[0].Items[0].VolumeM3 != .884 || sales[0].TotalPrice != o.TotalPrice || sales[0].TotalVolume != .884 {
		t.Fatalf("история продаж: %+v", sales)
	}
	stats, err := r.GetStatisticsSummary(ctx, 1, date, date)
	check(err)
	if stats.TotalBoardsProducedVolume != .909 || stats.SawingEfficiencyPercent != 30 {
		t.Fatalf("отгрузка исказила выпуск или КПД: %+v", stats)
	}
	if !errors.Is(r.DeleteSawing(ctx, 1, first), ErrOperationInUse) ||
		!errors.Is(r.CancelBoardReceipt(ctx, 1, receipt.ID, 1), ErrBoardReceiptUsed) {
		t.Fatal("разрешена отмена использованного источника")
	}
	check(r.DeleteOrder(ctx, 1, o.ID))
	verifyStock(1, 102, 110, .986)
	if !errors.Is(r.CancelBoardReceipt(ctx, 1, receipt.ID, 1), ErrBoardReceiptUsed) {
		t.Fatal("утрачена отметка о расходе поступления после отмены продажи")
	}
	check(r.DeleteSawing(ctx, 1, first))
}

func TestCatalogUnedgedConflictAndSaleReversal(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("INSERT INTO contractors(organization_id,name) VALUES (1,'Клиент')")
	a := domain.Board{BoardType: "unedged", Species: "Сосна", HeightMM: 30, LengthMM: 6000, Grade: "1", Count: 2, VolumeM3: .051}
	b := a
	b.Count, b.VolumeM3 = 6, .21
	other := b
	other.Grade = "2"
	receipt := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{other, a, b}}
	check(r.CreateBoardReceipt(ctx, 1, &receipt))
	o, err := r.CreateOrder(ctx, 1, catalogOrder(), []domain.OrderItem{catalogItem(a, 4, 1000)})
	check(err)
	if len(o.Items) != 1 || o.Items[0].VolumeM3 != .121 || o.TotalPrice != 121 {
		t.Fatalf("необрезная доска по замерам: %+v", o)
	}
	direct := domain.SaleItem{BoardType: a.BoardType, Species: a.Species, Grade: a.Grade, HeightMM: a.HeightMM,
		LengthMM: a.LengthMM, Count: 3, VolumeM3: 999, Price: 1000}
	sale, err := r.CreateSale(ctx, 1, &domain.Sale{CreatedBy: 1, ContractorID: 1, TruckNumber: "А123"}, []domain.SaleItem{direct})
	check(err)
	if sale.TotalVolume != .086 || sale.TotalPrice != 86 {
		t.Fatalf("прямая продажа: %+v", sale)
	}
	// Штук достаточно, но вместо 121 л получится 140 л.
	if _, err = r.CompleteOrder(ctx, 1, o.ID, 1); !errors.Is(err, ErrStockChanged) {
		t.Fatalf("незамеченное изменение объёма: %v", err)
	}
	current, err := r.GetOrderByID(ctx, 1, o.ID)
	check(err)
	sales, err := r.GetSales(ctx, 1, 5, 0)
	check(err)
	if current.Status != domain.OrderStatusNew || current.TotalPrice != 121 || len(sales) != 1 {
		t.Fatal("конфликт изменил заказ или записал продажу")
	}
	check(r.DeleteSale(ctx, 1, sale.ID))
	_, err = r.CompleteOrder(ctx, 1, o.ID, 1)
	check(err)
	check(r.DeleteOrder(ctx, 1, o.ID))
	for _, before := range receipt.Boards {
		var qty int
		var volume float64
		check(r.db.QueryRow(ctx, "SELECT count,volume_m3 FROM boards WHERE organization_id=1 AND id=$1", before.ID).Scan(&qty, &volume))
		if qty != before.Count || volume != before.VolumeM3 {
			t.Fatalf("партия %d после отмены: %d шт / %v м³", before.ID, qty, volume)
		}
	}
}

func TestCatalogConcurrentShortage(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("INSERT INTO contractors(organization_id,name) VALUES (1,'Клиент')")
	b := domain.Board{BoardType: "edged", Species: "Кедр", HeightMM: 30, WidthMM: 150, LengthMM: 6000, Count: 2}
	check(r.CreateBoardReceipt(ctx, 1, &domain.BoardReceipt{UserID: 1, Boards: []domain.Board{b, b}}))
	items := []domain.OrderItem{catalogItem(b, 3, 1000), catalogItem(b, 2, 500)}
	plan, err := r.CreateOrder(ctx, 1, catalogOrder(), items)
	check(err)
	if plan.Readiness != 80 || plan.MissingCount != 1 || plan.MissingPositions != 1 {
		t.Fatalf("нехватка по сумме строк: %+v", plan)
	}
	if _, err := r.CompleteOrder(ctx, 1, plan.ID, 1); !errors.Is(err, ErrStockChanged) {
		t.Fatalf("отгрузка при нехватке по сумме строк: %v", err)
	}
	results := make(chan error, 2)
	start := make(chan struct{})
	for range 2 {
		o, err := r.CreateOrder(ctx, 1, catalogOrder(), []domain.OrderItem{catalogItem(b, 3, 1000)})
		check(err)
		go func() {
			<-start
			_, err := r.CompleteOrder(ctx, 1, o.ID, 1)
			results <- err
		}()
	}
	close(start)
	err1, err2 := <-results, <-results
	if err1 != nil {
		err1, err2 = err2, err1
	}
	check(err1)
	if !errors.Is(err2, ErrStockChanged) {
		t.Fatalf("две отгрузки последних досок: %v", err2)
	}
	stock, err := r.GetAllBoards(ctx, 1, domain.BoardFilter{}, 10, 0)
	check(err)
	if len(stock) != 1 || stock[0].Count != 1 || stock[0].VolumeM3 != .027 {
		t.Fatalf("остаток после одновременных отгрузок: %+v", stock)
	}
}

func TestCatalogMigrationLegacyOrder(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	migrate := func(name string) {
		sql, err := os.ReadFile("../../migrations/" + name + ".sql")
		check(err)
		exec(string(sql))
	}
	migrate("000023_order_packing.down")
	migrate("000021_board_catalog.down")
	// Две партии по 9 л, одна цена. Итог по старым строкам 222,22, а не 222,21.
	exec(`INSERT INTO contractors(organization_id,name) VALUES (1,'Клиент');
		INSERT INTO boards(organization_id,position_number,species,grade,height_mm,width_mm,length_mm,count,volume_m3)
		SELECT 1,n,'Ель','А',25,100,3400,1,.009 FROM generate_series(1,3) n;
		INSERT INTO orders(organization_id,order_number,master_id,contractor_id,status) VALUES (1,1,1,1,'new');
		INSERT INTO order_boards(organization_id,order_id,board_id,position_number,species,grade,height_mm,width_mm,length_mm,count,volume_m3,price)
		SELECT 1,1,id,position_number,species,grade,height_mm,width_mm,length_mm,1,.009,12345 FROM boards WHERE position_number IN (2,3)`)
	for range 2 {
		migrate("000021_board_catalog.up")
		migrate("000023_order_packing.up")
	}
	orders, err := r.GetOrders(ctx, 1, 5, 0)
	check(err)
	if len(orders) != 1 || len(orders[0].Items) != 2 || orders[0].TotalPrice != 222.22 || orders[0].Readiness != 100 {
		t.Fatalf("история старого заказа: %+v", orders)
	}
	_, err = r.CompleteOrder(ctx, 1, orders[0].ID, 1)
	check(err)
	lines, err := r.GetOrderLines(ctx, 1, orders[0].ID)
	check(err)
	if len(lines) != 1 || lines[0].Count != 2 || lines[0].VolumeM3 != .018 || lines[0].LineTotal == nil || *lines[0].LineTotal != 222.22 {
		t.Fatalf("строки старой накладной: %+v", lines)
	}
	stock, err := r.GetAllBoards(ctx, 1, domain.BoardFilter{}, 10, 0)
	check(err)
	if len(stock) != 1 || stock[0].PositionNumber != 1 {
		t.Fatalf("старый заказ должен списать именно указанные партии: %+v", stock)
	}
}
