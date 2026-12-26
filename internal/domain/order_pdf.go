package domain

// OrderLine — строка накладной с характеристиками товара на момент заказа.
// Price — цена за штуку для столбов, за м³ для остальных товаров.
type OrderLine struct {
	Kind           string
	DiameterMM     int64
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
