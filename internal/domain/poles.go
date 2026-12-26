package domain

import "time"

// LogTradeItem — строка заказа или продажи. Характеристики и объём
// определяются на сервере по позиции сырья, цена задана за м³.
type LogTradeItem struct {
	ID             int64   `json:"id"`
	LogID          int64   `json:"log_id" validate:"gt=0"`
	PositionNumber int64   `json:"position_number"`
	BatchNumber    int64   `json:"batch_number"`
	Species        string  `json:"species"`
	LengthMM       int     `json:"length_mm"`
	DiameterMM     int     `json:"diameter_mm"`
	Count          int     `json:"count" validate:"gt=0"`
	ReadyCount     int     `json:"ready_count"`
	VolumeM3       float64 `json:"volume_m3"`
	Price          float64 `json:"price" validate:"gte=0"`
	Amount         float64 `json:"amount"`
}

// PoleTradeItem — заказ по характеристикам или списание конкретной партии.
// Нулевой диаметр означает, что он не указан. Цена задаётся за штуку.
type PoleTradeItem struct {
	ID          int64   `json:"id"`
	PoleID      int64   `json:"pole_id,omitempty"`
	Species     string  `json:"species" validate:"required,max=64"`
	LengthMM    int     `json:"length_mm" validate:"gt=0"`
	DiameterMM  int     `json:"diameter_mm" validate:"gte=0"`
	Count       int     `json:"count" validate:"gt=0"`
	PackedCount int     `json:"packed_count"`
	ReadyCount  int     `json:"ready_count"`
	Price       float64 `json:"price" validate:"gte=0"`
	Amount      float64 `json:"amount"`
}

// Pole — партия столбов с неизменным первоначальным количеством.
type Pole struct {
	ID           int64  `json:"id"`
	OperationID  int64  `json:"operation_id"`
	Species      string `json:"species" validate:"required,max=64"`
	LengthMM     int    `json:"length_mm" validate:"gt=0"`
	DiameterMM   int    `json:"diameter_mm" validate:"gte=0"`
	InitialCount int    `json:"initial_count"`
	Count        int    `json:"count" validate:"gt=0"`
}

// PoleOperation — нарезка из одной позиции сырья или внесение готовых
// столбов (LogID = 0). WasteMM — суммарная длина обрезков и пропилов.
type PoleOperation struct {
	ID          int64     `json:"id"`
	CreatedBy   int64     `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	LogID       int64     `json:"log_id"`
	LogCount    int       `json:"log_count"`
	LogVolumeM3 float64   `json:"log_volume_m3"`
	WasteMM     int       `json:"waste_mm"`
	Poles       []Pole    `json:"poles"`
}
