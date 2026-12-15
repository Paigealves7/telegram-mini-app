package domain

import (
	"math"
	"testing"
)

func TestBoardVolume(t *testing.T) {
	for _, tc := range []struct {
		height, width, length, count int
		want                         float64
	}{
		{50, 150, 6000, 40, 1.8},
		{25, 100, 4500, 1, 0.011},
		{25, 100, 4500, 2, 0.023}, // 22,5 л, округляем всю позицию
		{10, 50, 1000, 1, 0.001},
		{1000, 1000, 1000, 999_999_999, 999_999_999},
	} {
		got, err := BoardVolume(tc.height, tc.width, tc.length, tc.count)
		if err != nil || got != tc.want {
			t.Errorf("%+v: получили %v, ошибка %v", tc, got, err)
		}
	}
}

func TestBoardVolumeInvalid(t *testing.T) {
	for _, dims := range [][4]int{
		{0, 100, 6000, 1},
		{25, -100, 6000, 1},
		{25, 100, 6000, 0},
		{10, 50, 999, 1}, // меньше половины литра
		{1000, 1000, 1000, 1_000_000_000},
		{math.MaxInt32, math.MaxInt32, math.MaxInt32, math.MaxInt32},
	} {
		if v, err := BoardVolume(dims[0], dims[1], dims[2], dims[3]); err == nil {
			t.Errorf("%v: недопустимый объём принят: %v", dims, v)
		}
	}
}
