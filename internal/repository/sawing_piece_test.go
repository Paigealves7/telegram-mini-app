package repository

import "testing"

func TestSawingOneByOneUsesRemainingLitres(t *testing.T) {
	// 841 л на три бревна: 280, 281 (половина литра вверх), 280.
	volume, count := 0.841, 3
	for i, want := range []float64{0.561, 0.280, 0} {
		var err error
		volume, count, err = consumeLog(volume, count, 1, 0.001)
		if err != nil || volume != want || count != 2-i {
			t.Fatalf("бревно %d: осталось %d шт., %.3f м³, ошибка %v", i+1, count, volume, err)
		}
	}
}
