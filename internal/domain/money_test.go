package domain

import (
	"math"
	"testing"
)

func TestDecimalMoney(t *testing.T) {
	for _, tt := range []struct {
		price, volume float64
		want          int64
	}{
		{12345, 0.009, 11111}, // 111,105 ₽
		{1, 1.005, 101},
		{1, -1.005, -101},
		{0.01, 0.499, 0},
		{0.01, 0.500, 1},
		{9999999999.99, 1, MaxCents},
		{9999999999.99, 999999999.999, math.MaxInt64},
	} {
		if got := LineCents(tt.price, tt.volume); got != tt.want {
			t.Errorf("%v × %v: получили %d коп., ожидали %d", tt.price, tt.volume, got, tt.want)
		}
	}
	if Round2(1.005) != 1.01 || LineTotal(12345, 0.009) != 111.11 {
		t.Fatal("неверное округление половины копейки")
	}
	if got := Rubles(LineCents(1, 1.005) + LineCents(1, 1.005) + Cents(0.01)); got != 2.03 {
		t.Errorf("сумма округлённых позиций с доставкой = %v", got)
	}
}

func TestValidMoney(t *testing.T) {
	for _, v := range []float64{0, 0.01, 0.29, 1.23, 9999999999.99} {
		if !ValidMoney(v) {
			t.Errorf("отклонена сумма %v", v)
		}
	}
	for _, v := range []float64{-1, 0.001, 1.005, 1.999, 10000000000, math.NaN(), math.Inf(1)} {
		if ValidMoney(v) {
			t.Errorf("принята сумма %v", v)
		}
	}
}

func TestItemVolumeLitres(t *testing.T) {
	for _, tt := range []struct {
		count, take int
		stock, want float64
	}{
		{2, 1, 0.023, 0.012},
		{1, 1, 0.011, 0.011},
		{3, 3, 0.001, 0.001},
		{3, 1, 0.001, 0}, // выдача без объёма
		{2, 1, 0.001, 0}, // остаток без объёма
		{1, 1, 0, 0},
		{1, 1, 0.0011, 0},
		{1, 2, 1, 0},
		{1, -1, 1, 0},
		{math.MaxInt32, math.MaxInt32 - 1, 999999999.999, 999999999.533},
	} {
		if got := ItemVolume(tt.count, tt.stock, tt.take); got != tt.want {
			t.Errorf("%+v: получили %v м³", tt, got)
		}
	}
}
