package repository

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

// Каждая позиция брёвен привязана к партии. Кубатуру делим до литра так же,
// как при распиловке. При отгрузке нельзя менять уже выставленную сумму.
func priceLogs(ctx context.Context, tx pgx.Tx, orgID int64, items []domain.LogTradeItem, closing bool, totals *tradeTotals) error {
	seen := map[int64]bool{}
	for k := range items {
		i := &items[k]
		if i.LogID <= 0 || i.Count <= 0 || i.Count > math.MaxInt32 || seen[i.LogID] {
			return fmt.Errorf("%w: проверьте количество и повторы позиций брёвен", ErrInvalidAmount)
		}
		seen[i.LogID] = true
		var n int
		var volume float64
		err := tx.QueryRow(ctx, `SELECT l.position_number,a.batch_number,l.species,l.length_mm,l.diameter_mm,l.remaining_count,l.remaining_volume_m3
		FROM log_items l JOIN log_arrivals a ON a.organization_id=l.organization_id AND a.id=l.arrival_id
		WHERE l.organization_id=$1 AND l.id=$2 FOR UPDATE OF l`, orgID, i.LogID).Scan(
			&i.PositionNumber, &i.BatchNumber, &i.Species, &i.LengthMM, &i.DiameterMM, &n, &volume)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: %w", ErrStockChanged, ErrLogNotFound)
		}
		if err != nil {
			return err
		}
		if err := domain.ValidatePDFText(i.Species); err != nil {
			return err
		}
		rem, _, err := consumeLog(volume, n, i.Count, 0)
		if err != nil || (closing && domain.Litres(i.VolumeM3) != domain.Litres(volume)-domain.Litres(rem)) {
			return fmt.Errorf("%w: %w, брёвна №%d, остаток %d шт., %.3f м³", ErrStockChanged, ErrInsufficientStock, i.PositionNumber, n, volume)
		}
		i.ReadyCount = i.Count
		i.VolumeM3 = domain.M3(domain.Litres(volume) - domain.Litres(rem))
		if err := totals.add(i.Price, i.VolumeM3); err != nil {
			return err
		}
		i.Amount = domain.Rubles(domain.LineCents(i.Price, i.VolumeM3))
	}
	return nil
}

func (t *tradeTotals) addPole(i *domain.PoleTradeItem) error {
	i.Species = strings.TrimSpace(i.Species)
	if i.Species == "" || utf8.RuneCountInString(i.Species) > 64 || i.LengthMM <= 0 || i.LengthMM > math.MaxInt32 ||
		i.DiameterMM < 0 || i.DiameterMM > math.MaxInt32 || i.Count <= 0 || i.Count > math.MaxInt32 ||
		!domain.ValidMoney(i.Price) || domain.Cents(i.Price) > (domain.MaxCents-t.cents)/int64(i.Count) {
		return fmt.Errorf("%w: проверьте размеры, количество и цену за один столб", ErrInvalidAmount)
	}
	if err := domain.ValidatePDFText(i.Species); err != nil {
		return err
	}
	cents := domain.Cents(i.Price) * int64(i.Count)
	t.cents += cents
	i.Amount = domain.Rubles(cents)
	return nil
}

// На заказ столбы планируются по размеру даже с нулевого остатка.
// Каждая следующая строка видит только не подобранное в этом же заказе.
func poleAvailable(ctx context.Context, tx pgx.Tx, orgID, orderID int64, i domain.PoleTradeItem) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT GREATEST(0,COALESCE((SELECT SUM(count) FROM poles
		WHERE organization_id=$1 AND species=$2 AND length_mm=$3 AND diameter_mm=$4 AND count>0),0)
		- COALESCE((SELECT SUM(packed_count) FROM order_poles
		WHERE organization_id=$1 AND species=$2 AND length_mm=$3 AND diameter_mm=$4 AND order_id=$5 AND id<>$6),0))`,
		orgID, i.Species, i.LengthMM, i.DiameterMM, orderID, i.ID).Scan(&n)
	return n, err
}

func planTimber(ctx context.Context, tx pgx.Tx, orgID int64, o *domain.Order, totals *tradeTotals) error {
	if err := priceLogs(ctx, tx, orgID, o.LogItems, false, totals); err != nil {
		return err
	}
	for k := range o.LogItems {
		i := &o.LogItems[k]
		err := tx.QueryRow(ctx, `INSERT INTO order_logs(organization_id,order_id,log_id,position_number,batch_number,species,length_mm,diameter_mm,count,volume_m3,price,amount)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`, orgID, o.ID, i.LogID, i.PositionNumber, i.BatchNumber, i.Species, i.LengthMM, i.DiameterMM, i.Count, i.VolumeM3, i.Price, i.Amount).Scan(&i.ID)
		if err != nil {
			return err
		}
	}
	for k := range o.PoleItems {
		i := &o.PoleItems[k]
		i.ID, i.PoleID = 0, 0
		if err := totals.addPole(i); err != nil {
			return err
		}
		n, err := poleAvailable(ctx, tx, orgID, o.ID, *i)
		if err != nil {
			return err
		}
		i.PackedCount = min(i.Count, n)
		i.ReadyCount = i.PackedCount
		err = tx.QueryRow(ctx, `INSERT INTO order_poles(organization_id,order_id,species,length_mm,diameter_mm,count,packed_count,price,amount)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`, orgID, o.ID, i.Species, i.LengthMM, i.DiameterMM, i.Count, i.PackedCount, i.Price, i.Amount).Scan(&i.ID)
		if err != nil {
			return err
		}
	}
	return nil
}

// Подбираем столбы по FIFO. Строки с разной ценой могут расходовать одну партию.
func allocatePoles(ctx context.Context, tx pgx.Tx, orgID int64, sale *domain.Sale, t *tradeTotals) ([]domain.PoleTradeItem, error) {
	type spec struct {
		species          string
		length, diameter int
	}
	type lot struct {
		id    int64
		count int
	}
	stock := make(map[spec][]lot)
	var parts []domain.PoleTradeItem
	for k := range sale.PoleItems {
		i := &sale.PoleItems[k]
		i.PoleID = 0
		if err := t.addPole(i); err != nil {
			return nil, err
		}
		if sale.OrderID != nil && i.PackedCount != i.Count {
			return nil, fmt.Errorf("%w: соберите столбы полностью", ErrStockChanged)
		}
		key := spec{i.Species, i.LengthMM, i.DiameterMM}
		fifo, ok := stock[key]
		if !ok {
			rows, err := tx.Query(ctx, `SELECT id,count FROM poles
		WHERE organization_id=$1 AND species=$2 AND length_mm=$3 AND diameter_mm=$4 AND count>0
		ORDER BY id FOR UPDATE`, orgID, i.Species, i.LengthMM, i.DiameterMM)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var b lot
				if err := rows.Scan(&b.id, &b.count); err != nil {
					rows.Close()
					return nil, err
				}
				fifo = append(fifo, b)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
		left := i.Count
		for left > 0 && len(fifo) > 0 {
			b := &fifo[0]
			p := *i
			p.PoleID = b.id
			p.Count = min(b.count, left)
			p.Amount = domain.Rubles(domain.Cents(i.Price) * int64(p.Count))
			parts = append(parts, p)
			left -= p.Count
			b.count -= p.Count
			if b.count == 0 {
				fifo = fifo[1:]
			}
		}
		stock[key] = fifo
		if left > 0 {
			return nil, fmt.Errorf("%w: %w, не хватает столбов %d шт.", ErrStockChanged, ErrInsufficientStock, left)
		}
		i.ReadyCount, i.PackedCount = i.Count, i.Count
	}
	return parts, nil
}

func recordTimberSale(ctx context.Context, tx pgx.Tx, orgID int64, sale *domain.Sale, parts []domain.PoleTradeItem) error {
	for k := range sale.LogItems {
		i := &sale.LogItems[k]
		err := tx.QueryRow(ctx, `INSERT INTO sale_logs(organization_id,sale_id,log_id,position_number,batch_number,species,length_mm,diameter_mm,count,volume_m3,price,amount)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`, orgID, sale.ID, i.LogID, i.PositionNumber, i.BatchNumber, i.Species, i.LengthMM, i.DiameterMM, i.Count, i.VolumeM3, i.Price, i.Amount).Scan(&i.ID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE log_items SET remaining_count=remaining_count-$3, remaining_volume_m3=remaining_volume_m3-$4
		WHERE organization_id=$1 AND id=$2`, orgID, i.LogID, i.Count, i.VolumeM3); err != nil {
			return err
		}
	}
	if len(parts) == 0 {
		return nil
	}
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"sale_poles"}, []string{"organization_id", "sale_id", "pole_id", "species", "length_mm", "diameter_mm", "count", "price", "amount"},
		pgx.CopyFromSlice(len(parts), func(k int) ([]any, error) {
			p := parts[k]
			return []any{orgID, sale.ID, p.PoleID, p.Species, p.LengthMM, p.DiameterMM, p.Count, p.Price, p.Amount}, nil
		}))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE poles p SET count=p.count-a.count
		FROM (SELECT pole_id,SUM(count) AS count FROM sale_poles
			WHERE organization_id=$1 AND sale_id=$2 GROUP BY pole_id) a
		WHERE p.organization_id=$1 AND p.id=a.pole_id`, orgID, sale.ID)
	return err
}

// Два запроса на всю страницу. Остатки распределяем по строкам одного заказа,
// не резервируя товар для других клиентов.
func loadTimber(ctx context.Context, db orderQuerier, orgID int64, ids []int64, orders map[int64]*domain.Order) error {
	rows, err := db.Query(ctx, `SELECT a.order_id,a.id,a.log_id,a.position_number,a.batch_number,a.species,a.length_mm,a.diameter_mm,a.count,a.volume_m3,a.price,a.amount,
		l.remaining_count,l.remaining_volume_m3
		FROM order_logs a JOIN log_items l ON l.organization_id=a.organization_id AND l.id=a.log_id
		WHERE a.organization_id=$1 AND a.order_id=ANY($2) ORDER BY a.id`, orgID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var i domain.LogTradeItem
		var count int
		var volume float64
		if err := rows.Scan(&id, &i.ID, &i.LogID, &i.PositionNumber, &i.BatchNumber, &i.Species, &i.LengthMM, &i.DiameterMM, &i.Count, &i.VolumeM3, &i.Price, &i.Amount, &count, &volume); err != nil {
			return err
		}
		o := orders[id]
		rem, _, err := consumeLog(volume, count, i.Count, 0)
		if o.Status == domain.OrderStatusCompleted || (err == nil && domain.Litres(volume)-domain.Litres(rem) == domain.Litres(i.VolumeM3)) {
			i.ReadyCount = i.Count
		}
		o.LogItems = append(o.LogItems, i)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = db.Query(ctx, `SELECT a.order_id,a.id,a.species,a.length_mm,a.diameter_mm,a.count,a.packed_count,a.price,a.amount,
		GREATEST(0,LEAST(a.packed_count,COALESCE((SELECT SUM(p.count) FROM poles p WHERE p.organization_id=$1 AND p.count>0
			AND p.species=a.species AND p.length_mm=a.length_mm AND p.diameter_mm=a.diameter_mm),0)
			-SUM(a.packed_count) OVER (PARTITION BY a.order_id,a.species,a.length_mm,a.diameter_mm ORDER BY a.id)+a.packed_count))
		FROM order_poles a WHERE a.organization_id=$1 AND a.order_id=ANY($2) ORDER BY a.id`, orgID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var i domain.PoleTradeItem
		if err := rows.Scan(&id, &i.ID, &i.Species, &i.LengthMM, &i.DiameterMM, &i.Count, &i.PackedCount, &i.Price, &i.Amount, &i.ReadyCount); err != nil {
			return err
		}
		o := orders[id]
		if o.Status == domain.OrderStatusCompleted {
			i.ReadyCount = i.Count
		}
		o.PoleItems = append(o.PoleItems, i)
	}
	return rows.Err()
}
