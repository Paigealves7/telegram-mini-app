package domain

import "testing"

func TestSawingOutputAndWaste(t *testing.T) {
	op := SawingOperation{
		Logs:   []SawedLog{{Count: 1, VolumeM3: 0.28}, {Count: 2, VolumeM3: 0.46}},
		Boards: []Board{{VolumeM3: 0.18}, {VolumeM3: 0.045}},
	}
	op.CalculateTotals()
	if op.LogsCount != 3 || op.LogsVolume != 0.74 || op.BoardsVolume != 0.225 ||
		op.WasteVolume != 0.515 || op.EfficiencyPercent != 30.41 {
		t.Fatalf("неверные итоги распила: %+v", op)
	}

	s := StatisticsSummary{TotalLogsSawedVolume: 2.75, TotalBoardsProducedVolume: 0.72}
	s.CalculateSawingTotals()
	if s.TotalSawingWasteVolume != 2.03 || s.SawingEfficiencyPercent != 26.18 {
		t.Fatalf("неверные итоги периода: %+v", s)
	}
	s.TotalLogsSawedVolume, s.TotalBoardsProducedVolume = 0, 0
	s.CalculateSawingTotals()
	if s.TotalSawingWasteVolume != 0 || s.SawingEfficiencyPercent != 0 {
		t.Fatalf("неверные итоги пустого периода: %+v", s)
	}
}
