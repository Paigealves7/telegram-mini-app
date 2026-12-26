package repository

import (
	"context"
	"fmt"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

// Вызывается под блокировкой дров. Открытые заказы не резервируют склад.
func checkFirewoodOrderStock(ctx context.Context, tx pgx.Tx, orgID int64, items []domain.FirewoodOrderItem) error {
	requested := map[string]int64{}
	for _, p := range items {
		requested[p.Kind] += domain.Litres(p.VolumeM3)
	}
	if len(requested) == 0 {
		return nil
	}
	stock, err := readFirewoodStock(ctx, orgID, tx)
	if err != nil {
		return err
	}
	if missing := requested["split"] - max(domain.Litres(stock.SplitM3), 0); missing > 0 {
		return fmt.Errorf("%w: не хватает %.3f м³ колотых дров", ErrInsufficientStock, domain.M3(missing))
	}
	if missing := requested["round"] - max(domain.Litres(stock.RoundM3), 0); missing > 0 {
		return fmt.Errorf("%w: не хватает %.3f м³ чурбаков", ErrInsufficientStock, domain.M3(missing))
	}
	return nil
}

func firewoodOrderItems(ctx context.Context, db orderQuerier, orgID int64, id int64) ([]domain.FirewoodOrderItem, error) {
	rows, err := db.Query(ctx, `SELECT kind,volume_m3,price FROM order_firewood WHERE organization_id = $1 AND order_id=$2 ORDER BY id`, orgID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.FirewoodOrderItem, 0)
	for rows.Next() {
		var p domain.FirewoodOrderItem
		if err = rows.Scan(&p.Kind, &p.VolumeM3, &p.Price); err != nil {
			return nil, err
		}
		items = append(items, p)
	}
	return items, rows.Err()
}
