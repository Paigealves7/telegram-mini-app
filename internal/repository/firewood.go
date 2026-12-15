package repository

import (
	"context"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

func lockFirewood(ctx context.Context, tx pgx.Tx, orgID int64) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(900009, $1::int4)`, int32(orgID))
	return err
}

// CreateFirewoodArrival записывает приход дров (общий объём в м³).
func (r *Repository) CreateFirewoodArrival(ctx context.Context, orgID int64, supplierID, carrierID int64, truck string, volume float64, date string, userID int64) (*domain.FirewoodArrival, error) {
	a := domain.FirewoodArrival{SupplierID: supplierID, CarrierID: carrierID, TruckNumber: truck, VolumeM3: volume}
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := r.lockNumbering(ctx, tx, orgID); err != nil {
			return err
		}
		if err := lockFirewood(ctx, tx, orgID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
		INSERT INTO firewood_arrivals (organization_id, supplier_id, carrier_id, truck_number, volume_m3, arrival_date, created_by, batch_number)
		VALUES ($1, $2, $3, $4, $5, $6::date, $7, (SELECT COALESCE(MAX(batch_number), 0) + 1 FROM firewood_arrivals WHERE organization_id = $1))
		RETURNING id, batch_number, to_char(arrival_date, 'YYYY-MM-DD'), created_at`,
			orgID, supplierID, carrierID, truck, volume, date, userID).Scan(&a.ID, &a.BatchNumber, &a.ArrivalDate, &a.CreatedAt)
	})
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (r *Repository) GetFirewoodArrivals(ctx context.Context, orgID int64, limit, offset int, search ...string) ([]domain.FirewoodArrival, error) {
	rows, err := r.db.Query(ctx, `
		SELECT fa.id, fa.batch_number, fa.supplier_id, fa.carrier_id, fa.truck_number, fa.volume_m3, to_char(fa.arrival_date, 'YYYY-MM-DD'), fa.created_at
		FROM firewood_arrivals fa
		WHERE fa.organization_id = $1
			AND ($4 = '' OR ('Дрова №' || fa.batch_number::text) ILIKE $4 OR fa.truck_number ILIKE $4
				OR EXISTS (
					SELECT 1 FROM contractors c
					WHERE c.organization_id = fa.organization_id
						AND c.id IN (fa.supplier_id, fa.carrier_id) AND c.name ILIKE $4
				))
		ORDER BY fa.arrival_date DESC, fa.created_at DESC, fa.id DESC LIMIT $2 OFFSET $3`, orgID, limit, offset, journalSearchPattern(search))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.FirewoodArrival, 0)
	for rows.Next() {
		var a domain.FirewoodArrival
		if err := rows.Scan(&a.ID, &a.BatchNumber, &a.SupplierID, &a.CarrierID, &a.TruckNumber, &a.VolumeM3, &a.ArrivalDate, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetFirewoodStock считает остатки дров. Сырьё = приходы минус списания на переработку.
func (r *Repository) GetFirewoodStock(ctx context.Context, orgID int64) (*domain.FirewoodStock, error) {
	return readFirewoodStock(ctx, orgID, r.db)
}

func readFirewoodStock(ctx context.Context, orgID int64, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (*domain.FirewoodStock, error) {
	var s domain.FirewoodStock
	err := db.QueryRow(ctx, `SELECT stock.raw, stock.split, stock.round
	FROM (SELECT $1::bigint AS id) o CROSS JOIN LATERAL (`+firewoodStockQuery+`) stock`, orgID).
		Scan(&s.RawM3, &s.SplitM3, &s.RoundM3)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// Общий расчёт остатков для склада и обзора платформы. o.id — ID лесопилки.
const firewoodStockQuery = `WITH adjustments AS (
		SELECT COALESCE(SUM(raw_delta_m3),0) AS raw, COALESCE(SUM(split_delta_m3),0) AS split,
			COALESCE(SUM(round_delta_m3),0) AS round FROM firewood_stock_adjustments WHERE organization_id = o.id
	), production AS (
		SELECT COALESCE(SUM(raw_m3),0) AS raw, COALESCE(SUM(volume_m3) FILTER (WHERE kind='split'),0) AS split,
			COALESCE(SUM(volume_m3) FILTER (WHERE kind='round'),0) AS round FROM firewood_processing WHERE organization_id = o.id
	), shipped AS (
		SELECT COALESCE(SUM(f.volume_m3) FILTER (WHERE f.kind='split'),0) AS split,
			COALESCE(SUM(f.volume_m3) FILTER (WHERE f.kind='round'),0) AS round
		FROM order_firewood f JOIN orders ord ON ord.id = f.order_id AND ord.organization_id = f.organization_id
		WHERE f.organization_id = o.id AND ord.status = 'completed'
	), arrivals AS (
		SELECT COALESCE(SUM(volume_m3),0) AS volume, MAX(created_at) AS last_arrival_at
		FROM firewood_arrivals WHERE organization_id = o.id
	)
	SELECT arrivals.volume-p.raw+a.raw AS raw, p.split-s.split+a.split AS split,
		p.round-s.round+a.round AS round, arrivals.last_arrival_at
	FROM production p CROSS JOIN adjustments a CROSS JOIN shipped s CROSS JOIN arrivals`

func (r *Repository) DeleteFirewoodArrival(ctx context.Context, orgID int64, id int64) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := r.lockNumbering(ctx, tx, orgID); err != nil {
			return err
		}
		if err := lockFirewood(ctx, tx, orgID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM firewood_arrivals WHERE organization_id = $1 AND id=$2`, orgID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		stock, err := readFirewoodStock(ctx, orgID, tx)
		if err != nil {
			return err
		}
		if stock.RawM3 < 0 {
			return ErrInsufficientStock
		}
		return nil
	})
}

func (r *Repository) SetFirewoodStock(ctx context.Context, orgID int64, target, expected domain.FirewoodStock, actorID int64, reason string) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := lockOrgShare(ctx, tx, orgID); err != nil {
			return err
		}
		if err := lockFirewood(ctx, tx, orgID); err != nil {
			return err
		}
		current, err := readFirewoodStock(ctx, orgID, tx)
		if err != nil {
			return err
		}
		if expected != *current {
			return ErrStockChanged
		}
		if target == *current {
			return nil
		}
		name, role, err := adjustmentAuthor(ctx, tx, orgID, actorID)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO firewood_stock_adjustments
			(organization_id, raw_delta_m3, split_delta_m3, round_delta_m3, created_by,
			 raw_before_m3, split_before_m3, round_before_m3, author_name, author_role, reason)
			VALUES ($1, $2::numeric-$6::numeric, $3::numeric-$7::numeric, $4::numeric-$8::numeric, $5,
			 $6, $7, $8, $9, $10, $11)`,
			orgID, target.RawM3, target.SplitM3, target.RoundM3, actorID,
			current.RawM3, current.SplitM3, current.RoundM3, name, role, reason)
		return err
	})
}
