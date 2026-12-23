package repository

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"telegram-mini-app/internal/domain"
)

func TestSawingStockAndProduction(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	check(r.SeedDemoData(ctx, 1, 2))
	arr, err := r.GetLogArrivals(ctx, 1, 1, 0)
	check(err)
	const date = "2010-01-02" // Отдельный период без демонстрационных распилов.
	batch, err := r.CreateLogArrival(ctx, 1, &domain.LogArrival{
		ArrivalDate: date, TruckNumber: "А123", CreatedBy: 1,
		SupplierID: arr[0].SupplierID, CarrierID: arr[0].CarrierID,
	}, []domain.LogItem{
		{Species: "Ель", DiameterMM: 200, LengthMM: 6000, Count: 5, VolumeM3: 1.15},
		{Species: "Ель", DiameterMM: 300, LengthMM: 6000, Count: 3, VolumeM3: 1.56},
	})
	check(err)
	small, large := batch.Items[0].ID, batch.Items[1].ID
	stock := func(n int, v float64) {
		t.Helper()
		for _, want := range []domain.LogItem{{ID: small, Count: 5, VolumeM3: 1.15}, {ID: large, Count: n, VolumeM3: v}} {
			var count int
			var volume float64
			check(r.db.QueryRow(ctx, "SELECT remaining_count,remaining_volume_m3 FROM log_items WHERE organization_id=1 AND id=$1", want.ID).Scan(&count, &volume))
			if count != want.Count || volume != want.VolumeM3 {
				t.Fatalf("позиция %d: осталось %d шт., %.3f м³ вместо %d шт., %.3f м³", want.ID, count, volume, want.Count, want.VolumeM3)
			}
		}
	}
	saw := func(org int64, count int, volume float64) (*domain.SawingOperation, error) {
		return r.CreateSawingOperation(ctx, org, &domain.SawingOperation{WorkerID: 1, Date: date},
			[]domain.SawedLog{{LogID: &large, Count: count, VolumeM3: volume}},
			[]domain.Board{{Species: "Ель", HeightMM: 50, WidthMM: 100, LengthMM: 4000, Count: 10, VolumeM3: 0.001}})
	}
	if _, err := saw(2, 1, 0); !errors.Is(err, ErrLogNotFound) {
		t.Fatalf("распил чужих брёвен: %v", err)
	}
	if _, err := saw(1, 0, 0.15); !errors.Is(err, ErrSawingYieldExceedsInput) {
		t.Fatalf("принят завышенный выход: %v", err)
	}
	stock(3, 1.56)
	part, err := saw(1, 0, 0.29)
	check(err)
	stock(3, 1.27)
	last, err := saw(1, 3, 1.26)
	check(err)
	stock(0, 0)
	if last.Logs[0].VolumeM3 != 1.27 || last.Logs[0].Count != 3 {
		t.Fatalf("списание остатка: %+v", last.Logs)
	}
	if err := r.DeleteSawing(ctx, 1, part.ID); !errors.Is(err, ErrOperationInUse) {
		t.Fatalf("отмена оставляет объём без штук: %v", err)
	}
	check(r.DeleteSawing(ctx, 1, last.ID))
	stock(3, 1.27)
	check(r.DeleteSawing(ctx, 1, part.ID))
	stock(3, 1.56)
	// Два пильщика одновременно выбрали последние три бревна.
	type result struct {
		op  *domain.SawingOperation
		err error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			op, err := saw(1, 3, 0)
			results <- result{op, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	check(first.err)
	if !errors.Is(second.err, ErrInsufficientLogs) {
		t.Fatalf("конкурентное списание: %v", second.err)
	}
	stock(0, 0)
	check(r.DeleteSawing(ctx, 1, first.op.ID))
	stock(3, 1.56)
	op, err := saw(1, 1, 0)
	check(err)
	stock(2, 1.04)
	if op.Boards[0].VolumeM3 != 0.2 || op.Logs[0].VolumeM3 != 0.52 {
		t.Fatalf("неверный выход: %+v", op)
	}
	if err := r.DeleteSawing(ctx, 2, op.ID); err == nil {
		t.Fatal("удалён распил другой организации")
	}
	orders, err := r.GetOrders(ctx, 1, 1, 0)
	check(err)
	b := op.Boards[0]
	_, err = r.CreateSale(ctx, 1, &domain.Sale{ContractorID: orders[0].ContractorID, CreatedBy: 1, TruckNumber: "А123"},
		[]domain.SaleItem{{BoardID: b.ID, Count: b.Count, Price: 10000}})
	check(err)
	if err := r.DeleteSawing(ctx, 1, op.ID); !errors.Is(err, ErrOperationInUse) {
		t.Fatalf("отмена распила проданных досок: %v", err)
	}
	verify := func() {
		t.Helper()
		for _, query := range []string{"100×50×4000", "50×100×4000", "100 50 4000", "50 100 4000", "100 × 50 × 4000"} {
			ops, err := r.GetSawingOperations(ctx, 1, 10, 0, query)
			check(err)
			if len(ops) != 1 || ops[0].ID != op.ID || len(ops[0].Boards) != 1 || len(ops[0].Logs) != 1 ||
				ops[0].Boards[0].Count != 10 || ops[0].Boards[0].VolumeM3 != 0.2 || ops[0].Logs[0].Count != 1 {
				t.Fatalf("искажён журнал по запросу %q: %+v", query, ops)
			}
		}
		s, err := r.GetStatisticsSummary(ctx, 1, date, date)
		check(err)
		if s.TotalBoardsProducedVolume != 0.2 || s.TotalLogsSawedVolume != 0.52 {
			t.Fatalf("искажён отчёт: %+v", s)
		}
	}
	verify()
	empty := b
	empty.Count, empty.VolumeM3 = 0, 0
	b.Count, b.VolumeM3 = 1, 0.02
	check(r.UpdateBoard(ctx, 1, b, empty, 2, "Пересчёт"))
	verify()
	// После отката к прежней схеме восстанавливаем выпуск по всем движениям.
	for _, direction := range []string{"down", "down", "up", "up"} {
		sql, err := os.ReadFile("../../migrations/000018_sawing_output." + direction + ".sql")
		check(err)
		exec(string(sql))
	}
	edited := b
	edited.WidthMM = 120
	if err := r.UpdateBoard(ctx, 1, edited, b, 2, "Уточнение ширины"); !errors.Is(err, ErrOperationInUse) {
		t.Fatalf("изменение ширины проданной доски: %v", err)
	}
	exec(fmt.Sprintf("UPDATE boards SET width_mm=120 WHERE organization_id=1 AND id=%d", b.ID))
	// Повторное применение не должно заменять старый снимок новой геометрией.
	sql, err := os.ReadFile("../../migrations/000018_sawing_output.up.sql")
	check(err)
	exec(string(sql))
	verify()
}
