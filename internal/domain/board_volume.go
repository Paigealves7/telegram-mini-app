package domain

import (
	"errors"
	"math"
)

const (
	BoardTypeEdged   = "edged"
	BoardTypeUnedged = "unedged"
)

// NormalizeVolume проверяет позицию поступления и сохраняет объём с точностью до литра.
func (b *Board) NormalizeVolume() error {
	if b.BoardType == "" {
		b.BoardType = BoardTypeEdged
	}
	switch b.BoardType {
	case BoardTypeEdged:
		volume, err := BoardVolume(b.HeightMM, b.WidthMM, b.LengthMM, b.Count)
		if err != nil {
			return err
		}
		b.VolumeM3 = volume
	case BoardTypeUnedged:
		if b.HeightMM <= 0 || b.HeightMM > math.MaxInt32 ||
			b.LengthMM <= 0 || b.LengthMM > math.MaxInt32 ||
			b.Count <= 0 || b.Count > math.MaxInt32 {
			return errors.New("толщина, длина и количество должны быть положительными целыми числами до 2147483647")
		}
		if b.WidthMM < 0 || b.WidthMM > math.MaxInt32 {
			return errors.New("средняя ширина должна быть целым числом от 0 до 2147483647")
		}
		litres := Litres(b.VolumeM3)
		if litres <= 0 || litres > MaxLitres {
			return errors.New("укажите измеренный объём необрезной доски от 0,001 до 999999999,999 м³ с учётом округления")
		}
		b.VolumeM3 = M3(litres)
	default:
		return errors.New("неизвестный вид пиломатериала")
	}
	return nil
}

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
