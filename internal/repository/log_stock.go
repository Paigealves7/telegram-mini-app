package repository

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

var (
	ErrLogNotFound      = errors.New("позиция сырья не найдена")
	ErrInsufficientLogs = errors.New("недостаточно сырья в позиции")
	ErrInvalidSawing    = errors.New("некорректный распил")
)

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// Одно бревно списываем пропорционально остатку. Для группы допускаем
// фактический замер. Частичное списание только по объёму не меняет штуки.
func consumeLog(remVol float64, remCount, count int, volume float64) (float64, int, error) {
	if count < 0 || volume < 0 || math.IsNaN(volume) || math.IsInf(volume, 0) || (count == 0 && volume == 0) {
		return 0, 0, fmt.Errorf("%w: укажите количество брёвен или объём", ErrInvalidSawing)
	}
	if volume != round3(volume) {
		return 0, 0, fmt.Errorf("%w: укажите объём брёвен с точностью до 0,001 м³", ErrInvalidSawing)
	}
	if remCount <= 0 || remVol <= 0 || count > remCount || volume > remVol {
		left := strings.Replace(fmt.Sprintf("%.3f", remVol), ".", ",", 1)
		return 0, 0, fmt.Errorf("%w: осталось %d шт., %s м³", ErrInsufficientLogs, remCount, left)
	}
	if count == remCount || (count == 0 && volume == remVol) {
		return 0, 0, nil
	}
	litres, used := int64(math.Round(remVol*1000)), int64(math.Round(volume*1000))
	if volume == 0 || (count == 1 && volume < remVol) {
		// В БД объём точен до литра. Делим до умножения, чтобы избежать
		// переполнения int64 даже при максимальном числе брёвен (INT).
		n, k := int64(remCount), int64(count)
		used = litres/n*k + (litres%n*k+n/2)/n
	}
	if used <= 0 || used >= litres {
		return 0, 0, fmt.Errorf("%w: для части позиции укажите объём от 0,001 м³ и меньше остатка", ErrInvalidSawing)
	}
	return float64(litres-used) / 1000, remCount - count, nil
}
