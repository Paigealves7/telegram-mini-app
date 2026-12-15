package domain

import (
	"math"
	"math/big"
	"strconv"
)

const (
	MaxCents  int64 = 999_999_999_999 // NUMERIC(12,2)
	MaxLitres int64 = 999_999_999_999 // NUMERIC(12,3)
)

// Входные числа JSON и NUMERIC в моделях хранятся как float64.
// Восстанавливаем десятичную запись ДО арифметики, в частности до умножения.
func decimal(v float64) *big.Rat {
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(v, 'f', -1, 64))
	if !ok {
		return new(big.Rat) // NaN и Inf недопустимы в JSON.
	}
	return r
}

func roundedUnits(value *big.Rat, scale int64) int64 {
	// FloatString, как ROUND(numeric) в PostgreSQL, округляет половины от нуля.
	// При переполнении ParseInt насыщает результат до границы int64, за
	// пределами разрешённой суммы. Промежуточное произведение не переполняется.
	units, _ := strconv.ParseInt(value.Mul(value, big.NewRat(scale, 1)).FloatString(0), 10, 64)
	return units
}

func Cents(v float64) int64    { return roundedUnits(decimal(v), 100) }
func Rubles(v int64) float64   { return float64(v) / 100 }
func Litres(v float64) int64   { return roundedUnits(decimal(v), 1000) }
func M3(v int64) float64       { return float64(v) / 1000 }
func Round2(v float64) float64 { return Rubles(Cents(v)) }

func ValidMoney(v float64) bool {
	return v >= 0 && v <= Rubles(MaxCents) && v == Round2(v)
}

func LineCents(pricePerM3, volumeM3 float64) int64 {
	return roundedUnits(new(big.Rat).Mul(decimal(pricePerM3), decimal(volumeM3)), 100)
}

// LineTotal — сумма по позиции: цена за м³ × объём.
func LineTotal(pricePerM3, volumeM3 float64) float64 {
	return Rubles(LineCents(pricePerM3, volumeM3))
}

// ItemVolume — объём count штук позиции склада пропорционально её остатку.
// Ноль означает невозможность списания. Для каждой части нужно хотя бы 0,001 м³.
func ItemVolume(boardCount int, boardVolume float64, count int) float64 {
	if boardCount <= 0 || boardCount > math.MaxInt32 || count <= 0 || count > boardCount {
		return 0
	}
	litres := Litres(boardVolume)
	if litres <= 0 || litres > MaxLitres || M3(litres) != boardVolume {
		return 0
	}
	if count == boardCount {
		return boardVolume
	}
	// Целую часть выносим за скобки, чтобы произведение двух INT помещалось в int64.
	n, k := int64(boardCount), int64(count)
	taken := (litres/n)*k + ((litres%n)*k+n/2)/n
	if taken == 0 || taken >= litres {
		return 0
	}
	return M3(taken)
}
