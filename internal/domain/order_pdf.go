package domain

// OrderLine — строка накладной с характеристиками товара на момент заказа.
// Price — цена за 1 м³.
type OrderLine struct {
	FirewoodKind   string
	BoardID        int64
	PositionNumber int64
	BoardType      string
	Species        string
	Grade          string
	HeightMM       int64
	WidthMM        int64
	LengthMM       int64
	Count          int64
	VolumeM3       float64
	Price          float64
	LineTotal      *float64
}
