package repository

import (
	"errors"
	"testing"

	"telegram-mini-app/internal/domain"
)

func TestBoardReceiptStockAndYield(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	exec("UPDATE organization_members SET role='manager' WHERE organization_id=2")
	receive := func() domain.BoardReceipt {
		t.Helper()
		a := domain.BoardReceipt{Date: "2020-04-02", UserID: 1, Comment: "Остатки", Boards: []domain.Board{
			{HeightMM: 50, WidthMM: 100, LengthMM: 6000, Species: "Ель", Grade: "1", Count: 10, VolumeM3: .3},
			{HeightMM: 25, WidthMM: 100, LengthMM: 6000, Species: "Ель", Count: 10, VolumeM3: .15},
		}}
		check(r.CreateBoardReceipt(ctx, 1, &a))
		return a
	}
	stock := func() []domain.Board {
		b, err := r.GetAllBoards(ctx, 1, domain.BoardFilter{}, 100, 0)
		check(err)
		return b
	}
	stats := func() *domain.StatisticsSummary {
		s, err := r.GetStatisticsSummary(ctx, 1, "2000-01-01", "2100-01-01", true)
		check(err)
		return s
	}
	history := func(org int64) []domain.BoardReceipt {
		h, err := r.GetBoardReceipts(ctx, org, 50, 0)
		check(err)
		return h
	}
	unused := receive()
	if len(stock()) != 2 || len(history(2)) != 0 || stats().TotalBoardsProducedVolume != 0 {
		t.Fatal("ошибка учёта начальных остатков")
	}
	if err := r.CancelBoardReceipt(ctx, 2, unused.ID, 1); !errors.Is(err, ErrBoardReceiptNotFound) {
		t.Fatalf("чужая организация: %v", err)
	}
	check(r.CancelBoardReceipt(ctx, 1, unused.ID, 1))
	h := history(1)
	if len(stock()) != 0 || len(h) != 1 || h[0].CancelledAt == nil || h[0].CreatedAt.IsZero() || h[0].Author != "Иван Иванов" || h[0].Date != unused.Date || h[0].Comment != unused.Comment || h[0].Boards[0].Count != 10 {
		t.Fatal("ошибка отмены или аудита")
	}
	check(r.ResetTestData(ctx, 1))
	if len(history(1)) != 0 {
		t.Fatal("журнал не очищен")
	}
	check(r.SeedDemoData(ctx, 1, 2))
	before := stats()
	if before.TotalLogsSawedVolume <= 0 || before.TotalBoardsProducedVolume <= 0 {
		t.Fatal("нет контрольного распила")
	}
	orders, err := r.GetOrders(ctx, 1, 10, 0)
	check(err)
	client := orders[0].ContractorID
	protected := func(a domain.BoardReceipt) {
		t.Helper()
		if err := r.CancelBoardReceipt(ctx, 1, a.ID, 1); !errors.Is(err, ErrBoardReceiptUsed) {
			t.Fatalf("отмена использованной партии: %v", err)
		}
		for _, b := range stock() {
			if b.ID == a.Boards[0].ID && b.Count == 10 {
				return
			}
		}
		t.Fatal("частичная отмена партии")
	}
	sold := receive()
	sale, err := r.CreateSale(ctx, 1, &domain.Sale{ContractorID: client, CreatedBy: 1, TruckNumber: "А123"}, []domain.SaleItem{{BoardID: sold.Boards[1].ID, Count: 2, Price: 10000}})
	check(err)
	protected(sold)
	if stats().TotalSalesVolume <= before.TotalSalesVolume {
		t.Fatal("продажа не учтена")
	}
	check(r.DeleteSale(ctx, 1, sale.ID))
	protected(sold)
	reserved := receive()
	order, err := r.CreateOrder(ctx, 1, &domain.Order{MasterID: 1, ContractorID: client, Status: domain.OrderStatusNew}, []domain.OrderItem{{BoardID: reserved.Boards[1].ID, Count: 2, Price: 10000}})
	check(err)
	protected(reserved)
	_, err = r.CompleteOrder(ctx, 1, order.ID, 1)
	check(err)
	protected(reserved)
	adjusted := receive()
	_, err = r.AdjustStock(ctx, 1, "board", adjusted.Boards[1].ID, 1, "loss", "", 1)
	check(err)
	protected(adjusted)
	after := stats()
	if before.TotalLogsSawedVolume != after.TotalLogsSawedVolume || before.TotalBoardsProducedVolume != after.TotalBoardsProducedVolume {
		t.Fatal("прямое поступление изменило выход распила")
	}
}

func TestBoardReceiptPermissions(t *testing.T) {
	ctx, r, check, exec := stockTestDB(t)
	a := domain.BoardReceipt{UserID: 1, Boards: []domain.Board{{Species: "Ель", HeightMM: 50, WidthMM: 100, LengthMM: 6000, Count: 10, VolumeM3: .3}}}
	if err := r.CreateBoardReceipt(ctx, 2, &a); !errors.Is(err, ErrOrganizationMembershipNotFound) {
		t.Fatalf("доступ рабочего: %v", err)
	}
	exec("UPDATE organization_members SET role='master' WHERE organization_id=2")
	check(r.CreateBoardReceipt(ctx, 2, &a))
	if err := r.CancelBoardReceipt(ctx, 2, a.ID, 1); !errors.Is(err, ErrOrganizationMembershipNotFound) {
		t.Fatalf("отмена мастером: %v", err)
	}
	exec("UPDATE organization_members SET role='manager', is_active=false WHERE organization_id=2")
	if err := r.CancelBoardReceipt(ctx, 2, a.ID, 1); !errors.Is(err, ErrOrganizationMembershipNotFound) {
		t.Fatalf("доступ отключённого участника: %v", err)
	}
	exec("UPDATE organization_members SET is_active=true WHERE organization_id=2; UPDATE organizations SET is_active=false WHERE id=2")
	if err := r.CancelBoardReceipt(ctx, 2, a.ID, 1); !errors.Is(err, ErrOrganizationNotFound) {
		t.Fatalf("отмена при блокировке: %v", err)
	}
	if err := r.CreateBoardReceipt(ctx, 2, &a); !errors.Is(err, ErrOrganizationNotFound) {
		t.Fatalf("приход при блокировке: %v", err)
	}
	exec("UPDATE organizations SET is_active=true WHERE id=2")
	check(r.ResetTestData(ctx, 1))
	check(r.CancelBoardReceipt(ctx, 2, a.ID, 1))
}
