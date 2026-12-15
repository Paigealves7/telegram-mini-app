package repository

import (
	"context"
	"errors"
	"testing"

	"telegram-mini-app/internal/domain"
)

func TestValidateSawingYield(t *testing.T) {
	tests := []struct {
		name    string
		input   float64
		output  float64
		wantErr bool
	}{
		{name: "boards within input volume", input: 2.5, output: 2.4},
		{name: "rounding tolerance accepted", input: 2.5, output: 2.5004},
		{name: "boards exceed input volume", input: 2.5, output: 2.501, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateSawingYield(domain.Litres(tt.input), domain.Litres(tt.output))
			if tt.wantErr && !errors.Is(err, ErrSawingYieldExceedsInput) {
				t.Fatalf("ожидали ErrSawingYieldExceedsInput, получили %v", err)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("не ожидали ошибку, получили %v", err)
			}
		})
	}
}

func TestValidateOrderStock(t *testing.T) {
	tests := []struct {
		name    string
		items   []domain.OrderItem
		wantErr error
	}{
		{
			name:  "requested count within stock",
			items: []domain.OrderItem{{BoardID: 7, Count: 6}, {BoardID: 8, Count: 2}},
		},
		{
			name:    "one order line exceeds stock",
			items:   []domain.OrderItem{{BoardID: 7, Count: 11}},
			wantErr: ErrInsufficientStock,
		},
		{
			name:    "duplicate board lines summed against stock",
			items:   []domain.OrderItem{{BoardID: 7, Count: 6}, {BoardID: 7, Count: 5}},
			wantErr: ErrInsufficientStock,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stocks := map[int64]*domain.Board{
				7: {Count: 10, VolumeM3: 1.5},
				8: {Count: 2, VolumeM3: 0.3},
			}
			var gotErr error
			for _, item := range tt.items {
				if _, gotErr = takeBoard(stocks[item.BoardID], item.Count, nil); gotErr != nil {
					break
				}
			}
			if !errors.Is(gotErr, tt.wantErr) {
				t.Fatalf("ошибка = %v, ожидали %v", gotErr, tt.wantErr)
			}
		})
	}
}

func TestDuplicateBoardAllocation(t *testing.T) {
	b := domain.Board{Count: 2, VolumeM3: 0.017}
	totals, err := newTradeTotals(1.01, 2.02, []domain.FirewoodOrderItem{{Kind: "split", VolumeM3: 0.009, Price: 12345}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []float64{0.009, 0.008} {
		got, err := takeBoard(&b, 1, nil)
		if err != nil || got != want {
			t.Fatalf("списание %v, ожидалось %v, ошибка %v", got, want, err)
		}
		if err := totals.add(12345, got); err != nil {
			t.Fatal(err)
		}
	}
	if b.Count != 0 || b.VolumeM3 != 0 || totals.litres != 26 || totals.cents != 303+11111+9876+11111 {
		t.Fatalf("остаток %+v, итог %+v", b, totals)
	}
}

func TestOrderCompletionMismatch(t *testing.T) {
	want := 0.009
	for _, stock := range []domain.Board{{Count: 2, VolumeM3: 0.016}, {Count: 2, VolumeM3: 0.001}, {Count: 1}, {}} {
		b := stock
		if _, err := takeBoard(&b, 1, &want); !errors.Is(err, ErrStockChanged) || b != stock {
			t.Fatalf("остаток %+v изменился на %+v, ошибка %v", stock, b, err)
		}
	}
}

func TestAddPaymentRejectsInvalidMoneyBeforeTransaction(t *testing.T) {
	for _, amount := range []float64{-1, 0, 0.001, 0.005, 123.456, 10000000000} {
		if _, err := (&Repository{}).AddPayment(context.Background(), 1, 1, amount, "", 1); !errors.Is(err, ErrInvalidAmount) {
			t.Fatalf("оплата %v, ошибка %v", amount, err)
		}
	}
}

func TestTradeLimits(t *testing.T) {
	for _, pair := range [][2]float64{{1, 0.0009}, {0.001, 1}, {9999999999.99, 999999999.999}, {9999999999.99, 1}} {
		total := tradeTotals{cents: 1}
		if err := total.add(pair[0], pair[1]); !errors.Is(err, ErrInvalidAmount) {
			t.Fatalf("цена и объём %v, ошибка %v", pair, err)
		}
	}
}
