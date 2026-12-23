package repository

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"telegram-mini-app/internal/domain"
)

func TestBoardLabelDimensions(t *testing.T) {
	board := domain.Board{BoardType: domain.BoardTypeEdged, Species: "Сосна", HeightMM: 30, WidthMM: 150, LengthMM: 6000, Grade: "1"}
	label := boardLabel(board)
	if !strings.Contains(label, "150×30 мм · 6 м") {
		t.Fatalf("неверный размер: %s", label)
	}
	stored := reverseBoardLabelDimensions(label)
	if !strings.Contains(stored, "30×150 мм · 6 м") || reverseBoardLabelDimensions(stored) != label {
		t.Fatalf("неверный снимок размеров: %s", stored)
	}
	board.Species = "Сосна · 9×8 мм · 1 м"
	changed := label + " → " + boardLabel(board) + " · цена за м³ 1000 → 2000"
	storedChanged := reverseBoardLabelDimensions(changed)
	if strings.Count(storedChanged, "30×150 мм · 6 м") != 2 || !strings.Contains(storedChanged, board.Species) || reverseBoardLabelDimensions(storedChanged) != changed {
		t.Fatalf("искажён снимок изменения размеров: %s", storedChanged)
	}
	board.BoardType = domain.BoardTypeUnedged
	label = boardLabel(board)
	stored = reverseBoardLabelDimensions(label)
	if !strings.Contains(stored, "30×150 мм · 6 м") || reverseBoardLabelDimensions(stored) != label {
		t.Fatalf("неверный снимок средней ширины: %s", stored)
	}
	board.WidthMM = 0
	label = boardLabel(board)
	if !strings.Contains(label, " · 30 мм · 6 м") || reverseBoardLabelDimensions(label) != label {
		t.Fatalf("неверный размер необрезной доски: %s", label)
	}
}

// Отдельная временная схема без public в search_path. Нужна тестовая PostgreSQL
// с правом CREATE SCHEMA. Рабочие настройки подключения не используются.
func stockTestDB(t *testing.T) (context.Context, *Repository, func(error), func(string)) {
	dsn := os.Getenv("SAWMILL_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("задайте SAWMILL_TEST_DATABASE_URL для интеграционного теста")
	}
	t.Setenv("SUPER_ADMIN_IDS", "")
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	t.Cleanup(cancel)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	config, err := pgxpool.ParseConfig(dsn)
	check(err)
	schema := fmt.Sprintf("stock_test_%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, config)
	check(err)
	t.Cleanup(db.Close)
	exec := func(sql string) {
		t.Helper()
		_, err := db.Exec(ctx, sql)
		check(err)
	}
	exec("CREATE SCHEMA " + schema)
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	files, err := filepath.Glob("../../migrations/*.up.sql")
	check(err)
	for _, path := range files {
		sql, err := os.ReadFile(path)
		check(err)
		exec(string(sql))
	}
	exec(`UPDATE organizations SET is_demo=true WHERE id=1;
		INSERT INTO organizations (name, is_demo) VALUES ('Вторая', true);
		INSERT INTO users (username,display_name,password_hash) VALUES
			('chief','Иван Иванов','-'), ('platform','Анна Петрова','-');
		INSERT INTO organization_members (organization_id,user_id,role)
			VALUES (1,1,'manager'),(2,1,'worker')`)
	return ctx, NewRepository(db), check, exec
}

func TestOrganizationNumberingAndStock(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	for _, org := range []int64{1, 2} {
		check(r.SeedDemoData(ctx, org, 2))
	}
	verifyDemo := func(org int64) {
		t.Helper()
		arr, err := r.GetLogArrivals(ctx, org, 10, 0)
		check(err)
		saw, err := r.GetSawingOperations(ctx, org, 10, 0)
		check(err)
		wood, err := r.GetFirewoodArrivals(ctx, org, 10, 0)
		check(err)
		production, err := r.FirewoodProcessing(ctx, org, 10, 0)
		check(err)
		sales, err := r.GetSales(ctx, org, 10, 0)
		check(err)
		orders, err := r.GetOrders(ctx, org, 10, 0)
		check(err)
		if len(arr) != 2 || arr[0].BatchNumber != 2 || arr[1].BatchNumber != 1 || arr[1].Items[0].PositionNumber != 1 ||
			len(saw) != 1 || saw[0].BatchNumber != 1 || saw[0].Boards[0].PositionNumber != 1 ||
			len(wood) != 1 || wood[0].BatchNumber != 1 || len(production) != 2 || production[0].BatchNumber != 2 ||
			len(sales) != 1 || sales[0].SaleNumber != 1 || sales[0].Items[0].PositionNumber != 1 ||
			len(orders) != 2 || orders[0].OrderNumber != 2 || orders[1].OrderNumber != 1 {
			t.Fatalf("нарушена нумерация в организации %d", org)
		}
	}
	verifyDemo(1)
	verifyDemo(2)
	arr, err := r.GetLogArrivals(ctx, 1, 2, 0)
	check(err)
	create := func() (*domain.LogArrival, error) {
		return r.CreateLogArrival(ctx, 1, &domain.LogArrival{SupplierID: arr[0].SupplierID, CarrierID: arr[0].CarrierID,
			TruckNumber: "А123", ArrivalDate: "2026-12-15", CreatedBy: 1, BatchNumber: 999},
			[]domain.LogItem{{LengthMM: 4000, DiameterMM: 200, Species: "Ель", Count: 10, VolumeM3: 2}})
	}
	results := make(chan error, 8)
	for range cap(results) {
		go func() { _, err := create(); results <- err }()
	}
	for range cap(results) {
		check(<-results)
	}
	all, err := r.GetLogArrivals(ctx, 1, 20, 0)
	check(err)
	// Время начала транзакции не определяет порядок получения блокировки.
	sort.Slice(all, func(i, j int) bool { return all[i].BatchNumber > all[j].BatchNumber })
	if len(all) != 10 {
		t.Fatalf("ожидалось 10 приходов, получено %d", len(all))
	}
	for i, arrival := range all {
		if arrival.BatchNumber != int64(len(all)-i) {
			t.Fatal("пропуск или дубль после параллельных приходов")
		}
	}
	check(r.DeleteLogArrival(ctx, 1, all[2].ID))
	next, err := create()
	check(err)
	if next.BatchNumber != 11 {
		t.Fatal("заполнен пропуск в середине")
	}
	check(r.DeleteLogArrival(ctx, 1, next.ID))
	next, err = create()
	check(err)
	if next.BatchNumber != 11 {
		t.Fatal("номер хвоста не освободился")
	}
	saw := func() *domain.SawingOperation {
		op, err := r.CreateSawingOperation(ctx, 1, &domain.SawingOperation{WorkerID: 1, Date: "2026-12-15"},
			[]domain.SawedLog{{LogID: &next.Items[0].ID, Count: 5, VolumeM3: 1}},
			[]domain.Board{{Species: "Ель", HeightMM: 50, WidthMM: 100, LengthMM: 4000, Count: 10, VolumeM3: 0.2}})
		check(err)
		return op
	}
	check(r.DeleteSawing(ctx, 1, saw().ID))
	op := saw()
	if op.BatchNumber != 2 || op.Boards[0].PositionNumber != 4 {
		t.Fatal("нарушена нумерация распила")
	}
	orders, err := r.GetOrders(ctx, 1, 10, 0)
	check(err)
	check(r.DeleteOrder(ctx, 1, orders[0].ID))
	order, err := r.CreateOrder(ctx, 1, &domain.Order{MasterID: 1, ContractorID: orders[0].ContractorID, Status: domain.OrderStatusNew},
		[]domain.OrderItem{{BoardID: op.Boards[0].ID, Count: 1, Price: 15000}})
	check(err)
	if order.OrderNumber != 2 {
		t.Fatal("номер заказа не освободился")
	}
	woodArrival := func() *domain.FirewoodArrival {
		a, err := r.CreateFirewoodArrival(ctx, 1, arr[0].SupplierID, arr[0].CarrierID, "А234", 2, "2026-12-15", 1)
		check(err)
		return a
	}
	check(r.DeleteFirewoodArrival(ctx, 1, woodArrival().ID))
	if woodArrival().BatchNumber != 2 {
		t.Fatal("номер прихода дров не освободился")
	}
	process := func() domain.FirewoodProcessing {
		p := domain.FirewoodProcessing{Kind: "round", VolumeM3: 1, Performer: "Бригада", Date: "2026-12-15"}
		check(r.CreateFirewoodProcessing(ctx, 1, &p, 1))
		return p
	}
	check(r.DeleteFirewoodProcessing(ctx, 1, process().ID))
	if process().BatchNumber != 3 {
		t.Fatal("номер переработки не освободился")
	}
	sell := func() *domain.Sale {
		s, err := r.CreateSale(ctx, 1, &domain.Sale{ContractorID: order.ContractorID, CreatedBy: 1, TruckNumber: "А123"},
			[]domain.SaleItem{{BoardID: op.Boards[0].ID, Count: 1, Price: 15000}})
		check(err)
		return s
	}
	check(r.DeleteSale(ctx, 1, sell().ID))
	second := sell()
	if second.SaleNumber != 2 {
		t.Fatal("номер продажи не освободился")
	}
	check(r.DeleteSale(ctx, 1, second.ID))

	logID := next.Items[0].ID
	if _, err = r.AdjustStock(ctx, 2, "log", logID, 1, "loss", "", 1); !errors.Is(err, ErrLogNotFound) {
		t.Fatalf("доступ к чужому сырью: %v", err)
	}
	logs, err := r.GetAllLogs(ctx, 2, domain.LogFilter{}, 10, 0)
	check(err)
	if _, err = r.AdjustStock(ctx, 2, "log", logs[0].ID, 1, "loss", "", 1); !errors.Is(err, ErrOrganizationMembershipNotFound) {
		t.Fatalf("использована роль из чужой организации: %v", err)
	}
	a, err := r.AdjustStock(ctx, 1, "log", logID, 1, "loss", "", 1)
	check(err)
	if a.UserRole != "manager" || !strings.Contains(a.ItemLabel, "партия №11") || *a.BeforeCount != 5 || *a.AfterCount != 4 {
		t.Fatalf("неверное списание: %+v", a)
	}
	b := op.Boards[0]
	b.Count, b.VolumeM3 = 9, 0.18
	check(r.UpdateBoard(ctx, 1, b, op.Boards[0], 2, "Пересчёт"))
	current, err := r.GetFirewoodStock(ctx, 1)
	check(err)
	check(r.SetFirewoodStock(ctx, 1, domain.FirewoodStock{RawM3: 7.1234567, SplitM3: 2, RoundM3: 0}, *current, 2, "Инвентаризация"))
	exec(`UPDATE organization_members SET role='worker' WHERE user_id=1;
		UPDATE users SET display_name='Другое имя' WHERE id=1`)
	history, err := r.ListStockAdjustments(ctx, 1, 20, 0)
	check(err)
	if len(history) != 5 || history[4].UserName != "Иван Иванов" || history[4].UserRole != "manager" ||
		history[3].Note != "Пересчёт" || history[3].DeltaCount != -1 || history[0].UserRole != "super_admin" ||
		history[0].Kind != "firewood_raw" || *history[0].AfterVolume != 7.1234567 || history[0].Reason != "Инвентаризация" {
		t.Fatalf("неверный журнал: %+v", history)
	}
	other, err := r.ListStockAdjustments(ctx, 2, 20, 0)
	check(err)
	if len(other) != 0 {
		t.Fatal("в журнале есть чужие операции")
	}
	check(r.ResetTestData(ctx, 1))
	first, err := create()
	check(err)
	if first.BatchNumber != 1 || first.Items[0].PositionNumber != 1 {
		t.Fatal("сброс не вернул №1")
	}
	check(r.SeedDemoData(ctx, 1, 2))
	verifyDemo(1)
	verifyDemo(2)
}
