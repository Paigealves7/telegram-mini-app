package repository

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func TestConsumeLog(t *testing.T) {
	tests := []struct {
		name      string
		remVol    float64
		remCount  int
		count     int
		volume    float64
		wantVol   float64
		wantCount int
		wantErr   error
	}{
		{"весь объём", 10, 20, 0, 10, 0, 0, nil},
		{"объём без целых брёвен", 10, 20, 0, 5, 5, 20, nil},
		{"точные штуки и объём", 4, 7, 3, 1, 3, 4, nil},
		{"только штуки", 4, 7, 3, 0, 2.286, 4, nil},
		{"округляем списание вверх при половине литра", 1.001, 2, 1, 0, 0.5, 1, nil},
		{"последние штуки забирают весь остаток", 1.001, 2, 2, 1, 0, 0, nil},
		{"последнее бревно без объёма", 0.567, 1, 1, 0, 0, 0, nil},
		{"превышение объёма", 10, 20, 20, 10.01, 0, 0, ErrInsufficientLogs},
		{"превышение штук", 10, 20, 21, 0, 0, 0, ErrInsufficientLogs},
		{"из пустой позиции нельзя", 0, 0, 0, 0.5, 0, 0, ErrInsufficientLogs},
		{"останутся штуки без объёма", 1, 2, 1, 1, 0, 0, ErrInvalidSawing},
		{"остаток меньше точности учёта", 0.001, 2, 1, 0, 0, 0, ErrInvalidSawing},
		{"не округляем часть до всей позиции", 1, 5, 0, 0.9996, 0, 0, ErrInvalidSawing},
		{"списание меньше точности учёта", 0.001, 3, 1, 0, 0, 0, ErrInvalidSawing},
		{"нет расхода", 1, 2, 0, 0, 0, 0, ErrInvalidSawing},
		{"отрицательное количество", 1, 2, -1, 0.5, 0, 0, ErrInvalidSawing},
		{"отрицательный объём", 1, 2, 1, -0.5, 0, 0, ErrInvalidSawing},
		{"нечисловой объём", 1, 2, 1, math.NaN(), 0, 0, ErrInvalidSawing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vol, cnt, err := consumeLog(tt.remVol, tt.remCount, tt.count, tt.volume)
			if !errors.Is(err, tt.wantErr) || vol != tt.wantVol || cnt != tt.wantCount {
				t.Errorf("получили (%v, %d, %v), ожидали (%v, %d, %v)", vol, cnt, err, tt.wantVol, tt.wantCount, tt.wantErr)
			}
		})
	}

	_, _, err := consumeLog(10, 20, 0, 11)
	if err == nil || !strings.Contains(err.Error(), "10,000") {
		t.Errorf("в сообщении должен быть остаток с запятой: %v", err)
	}
}
