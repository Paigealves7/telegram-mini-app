package repository

import (
	"fmt"

	"telegram-mini-app/internal/domain"
)

// Строки с одной доской получают свою долю от ещё не распределённых литров.
// При закрытии заказа проверяем каждую строку, включая строки с разными ценами.
func takeBoard(b *domain.Board, count int, expected *float64) (float64, error) {
	if expected != nil && (b == nil || count > b.Count) {
		return 0, ErrStockChanged
	}
	if b == nil {
		return 0, ErrBoardNotFound
	}
	if b.Count <= 0 {
		return 0, ErrBoardEmpty
	}
	if count <= 0 || count > b.Count {
		return 0, ErrInsufficientStock
	}
	volume := domain.ItemVolume(b.Count, b.VolumeM3, count)
	litres := domain.Litres(volume)
	remaining := domain.Litres(b.VolumeM3) - litres
	if litres <= 0 || (count < b.Count && remaining <= 0) || (expected != nil && domain.Litres(*expected) != litres) {
		return 0, fmt.Errorf("%w: доска №%d, проверьте объём списания", ErrStockChanged, b.PositionNumber)
	}
	b.Count -= count
	b.VolumeM3 = domain.M3(remaining)
	return volume, nil
}

// Итоги должны помещаться в NUMERIC(12,2) и NUMERIC(12,3) уже при создании заказа.
type tradeTotals struct {
	cents, litres int64
}

func newTradeTotals(delivery, extra float64, firewood []domain.FirewoodOrderItem) (tradeTotals, error) {
	var t tradeTotals
	if !domain.ValidMoney(delivery) || !domain.ValidMoney(extra) {
		return t, ErrInvalidAmount
	}
	t.cents = domain.Cents(delivery) + domain.Cents(extra)
	if t.cents > domain.MaxCents {
		return t, ErrInvalidAmount
	}
	for _, p := range firewood {
		if err := t.add(p.Price, p.VolumeM3); err != nil {
			return t, err
		}
	}
	return t, nil
}

func (t *tradeTotals) add(price, volume float64) error {
	if !domain.ValidMoney(price) || volume <= 0 || volume > domain.M3(domain.MaxLitres) {
		return ErrInvalidAmount
	}
	litres := domain.Litres(volume)
	if domain.M3(litres) != volume || litres > domain.MaxLitres-t.litres {
		return fmt.Errorf("%w: проверьте объём с точностью до 0,001 м³", ErrInvalidAmount)
	}
	cents := domain.LineCents(price, volume)
	if cents > domain.MaxCents-t.cents {
		return ErrInvalidAmount
	}
	t.cents += cents
	t.litres += litres
	return nil
}
