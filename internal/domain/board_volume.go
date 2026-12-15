package domain

import (
	"errors"
	"math"
)

// BoardVolume считает всю позицию в мм³ и один раз округляет до литров.
func BoardVolume(heightMM, widthMM, lengthMM, count int) (float64, error) {
	const mm3PerLitre int64 = 1_000_000
	// После округления объём должен помещаться в NUMERIC(12,3).
	const maxMM3 = 1_000_000_000_000*mm3PerLitre - mm3PerLitre/2 - 1
	mm3 := int64(1)
	for _, n := range []int{heightMM, widthMM, lengthMM, count} {
		if n <= 0 || n > math.MaxInt32 {
			return 0, errors.New("размеры и количество должны быть положительными целыми числами до 2147483647")
		}
		if mm3 > maxMM3/int64(n) {
			return 0, errors.New("слишком большой объём досок")
		}
		mm3 *= int64(n)
	}
	litres := (mm3 + mm3PerLitre/2) / mm3PerLitre
	if litres == 0 {
		return 0, errors.New("объём досок после округления равен нулю")
	}
	return float64(litres) / 1000, nil
}
