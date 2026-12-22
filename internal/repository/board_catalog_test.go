package repository

import (
	"errors"
	"testing"

	"telegram-mini-app/internal/domain"
)

func TestBoardAllocationLitreLimit(t *testing.T) {
	// Каждая доска 0,5 л, партии округлялись по отдельности.
	item := domain.OrderItem{BoardType: domain.BoardTypeEdged, Species: "Ель", Grade: "1",
		HeightMM: 10, WidthMM: 50, LengthMM: 1000, Price: 15, Count: 2}
	for _, counts := range [][]int{{1, 1}, {6, 1, 1}, {1, 1, 6}} {
		stock := boardStock{make(map[int64]*domain.Board), make(map[boardSpec][]*domain.Board)}
		item.Count = 0
		for j, n := range counts {
			b := &domain.Board{ID: int64(j + 1), Species: item.Species, Grade: item.Grade,
				HeightMM: item.HeightMM, WidthMM: item.WidthMM, LengthMM: item.LengthMM, Count: n}
			if err := b.NormalizeVolume(); err != nil {
				t.Fatal(err)
			}
			stock.add(b)
			item.Count += n
		}
		parts, err := stock.allocate(&item, false)
		if item.Count == 2 {
			if !errors.Is(err, ErrStockChanged) {
				t.Fatalf("литр нельзя распределить по двум партиям: %v", err)
			}
			continue
		}
		if err != nil || len(parts) != len(counts) {
			t.Fatalf("распределение %v: %v, %v", counts, parts, err)
		}
		var litres, cents, physical int64
		for _, p := range parts {
			if p.item.VolumeM3 <= 0 || p.stockVolume <= 0 {
				t.Fatalf("нулевая часть: %+v", p)
			}
			litres += domain.Litres(p.item.VolumeM3)
			cents += domain.Cents(p.amount)
			physical += domain.Litres(p.stockVolume)
		}
		if litres != 4 || cents != 6 || physical != 5 {
			t.Fatalf("литры %d, копейки %d, склад %d", litres, cents, physical)
		}
	}
}

func TestBoardAllocationMixedReferences(t *testing.T) {
	stock := boardStock{make(map[int64]*domain.Board), make(map[boardSpec][]*domain.Board)}
	for _, id := range []int64{10, 11} {
		stock.add(&domain.Board{ID: id, BoardType: domain.BoardTypeUnedged, Species: "Кедр",
			Grade: "2", HeightMM: 30, LengthMM: 6000, Count: 3, VolumeM3: .123})
	}
	legacy := domain.OrderItem{BoardID: 10, Grade: "1", Count: 1, VolumeM3: .041}
	p, err := stock.allocate(&legacy, true)
	if err != nil || len(p) != 1 || p[0].item.Grade != "1" {
		t.Fatalf("утрачен старый снимок: %+v, %v", p, err)
	}
	spec := domain.OrderItem{BoardType: domain.BoardTypeUnedged, Species: "Кедр",
		Grade: "2", HeightMM: 30, LengthMM: 6000, Count: 4, VolumeM3: 999}
	p, err = stock.allocate(&spec, false)
	if err != nil || len(p) != 2 || p[0].item.Count != 2 || p[1].item.Count != 2 || spec.VolumeM3 != .164 {
		t.Fatalf("остаток после адресного списания: %+v, %v", p, err)
	}
	if _, err := stock.allocate(&legacy, true); !errors.Is(err, ErrStockChanged) {
		t.Fatalf("повторное списание по идентификатору: %v", err)
	}
	spec.Count = 2
	if _, err := stock.allocate(&spec, false); !errors.Is(err, ErrInsufficientStock) {
		t.Fatalf("повторное списание по спецификации: %v", err)
	}
}

func TestMergeCatalogItemsPreservesFIFO(t *testing.T) {
	a := domain.OrderItem{BoardType: domain.BoardTypeEdged, Species: "Ель", Grade: "1",
		HeightMM: 25, WidthMM: 100, LengthMM: 3400, Count: 1, Price: 12345}
	b, otherPrice, legacy := a, a, a
	b.Grade, otherPrice.Price, legacy.BoardID = "2", 14000, 50
	items, err := mergeCatalogItems([]domain.OrderItem{a, b, a, otherPrice, a, legacy, a})
	if err != nil || len(items) != 6 || items[0].Count != 2 || items[1] != b ||
		items[2] != otherPrice || items[3] != a || items[4] != legacy || items[5] != a {
		t.Fatalf("порядок строк: %+v, %v", items, err)
	}
}
