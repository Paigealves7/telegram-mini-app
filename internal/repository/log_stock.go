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

// consumeLog списывает только фактически выбранные штуки. Объём без штук
// означает часть бревна, кроме однозначного списания всего остатка.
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
	if volume == 0 {
		// В БД объём точен до литра. Делим до умножения, чтобы избежать
		// переполнения int64 даже при максимальном числе брёвен (INT).
		litres, n, k := int64(math.Round(remVol*1000)), int64(remCount), int64(count)
		volume = float64(litres/n*k+(litres%n*k+n/2)/n) / 1000
	}
	if volume <= 0 || volume >= remVol {
		return 0, 0, fmt.Errorf("%w: для части позиции укажите объём от 0,001 м³ и меньше остатка", ErrInvalidSawing)
	}
	return round3(remVol - volume), remCount - count, nil
}
