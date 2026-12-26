package repository

import "errors"

var (
	ErrOrderChanged     = errors.New("Состав заказа был изменён, обновите страницу и проверьте перед завершением")
	ErrStockChanged     = errors.New("остатки или характеристики товара изменились. Обновите данные и проверьте позиции")
	ErrInvalidAmount    = errors.New("некорректная сумма или объём. Укажите сумму с точностью до копеек и объём до 0,001 м³")
	ErrOrderCanceledPDF = errors.New("накладная недоступна для отменённого заказа")
)
