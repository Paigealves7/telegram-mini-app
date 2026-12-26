package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

var (
	ErrOperationInUse = errors.New("запись связана с другими операциями")
	ErrOrderSaleLink  = errors.New("для завершённого заказа не удалось однозначно определить связанную продажу")
)

var ErrResetNotDemo = errors.New("сброс тестовых данных и нумерации доступен только для демонстрационных организаций")

func (r *Repository) ResetTestData(ctx context.Context, orgID int64) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		org, err := r.lockOrgExclusive(ctx, tx, orgID)
		if err != nil {
			return err
		}
		if err := clearDemoOperations(ctx, tx, org); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE organizations SET last_order_number = 0 WHERE id = $1`, orgID)
		return err
	})
}

func clearDemoOperations(ctx context.Context, tx pgx.Tx, org *domain.Organization) error {
	if !org.IsDemo {
		return ErrResetNotDemo
	}
	if err := lockFirewood(ctx, tx, org.ID); err != nil {
		return err
	}
	tables := []string{
		"order_logs", "order_poles", "sale_logs", "sale_poles", "pole_adjustments", "poles", "pole_operations",
		"order_payments", "order_boards", "order_firewood", "sale_boards", "sales", "orders",
		"sawed_logs", "boards", "board_receipts", "sawing_operations", "log_items", "log_arrivals",
		"firewood_processing", "firewood_arrivals", "stock_adjustments", "firewood_stock_adjustments",
	}
	for _, table := range tables {
		if _, err := tx.Exec(ctx, "DELETE FROM "+table+" WHERE organization_id = $1", org.ID); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) SeedDemoData(ctx context.Context, orgID, actorID int64) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		org, err := r.lockOrgExclusive(ctx, tx, orgID)
		if err != nil {
			return err
		}
		if err := clearDemoOperations(ctx, tx, org); err != nil {
			return err
		}

		supplier := domain.Contractor{Name: "ООО «СеверЛесЗаготовка»", IsSupplier: true}
		carrier := domain.Contractor{Name: "ИП Морозов А.В. (Лесовозы)", IsCarrier: true}
		builder := domain.Contractor{Name: "СК «УютСтрой»", IsClient: true}
		store := domain.Contractor{Name: "База стройматериалов «Кедр»", IsClient: true}
		for _, contractor := range []*domain.Contractor{&supplier, &carrier, &builder, &store} {
			err := tx.QueryRow(ctx, `INSERT INTO contractors (organization_id, name, is_supplier, is_carrier, is_client)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (organization_id, name) DO UPDATE SET
					is_supplier = contractors.is_supplier OR EXCLUDED.is_supplier,
					is_carrier = contractors.is_carrier OR EXCLUDED.is_carrier,
					is_client = contractors.is_client OR EXCLUDED.is_client,
					is_active = TRUE
				RETURNING id`, orgID, contractor.Name, contractor.IsSupplier, contractor.IsCarrier, contractor.IsClient).Scan(&contractor.ID)
			if err != nil {
				return err
			}
		}

		boards, err := seedDemoProduction(ctx, tx, orgID, actorID, supplier.ID, carrier.ID)
		if err != nil {
			return err
		}
		first := domain.Order{MasterID: actorID, ContractorID: builder.ID, DeliveryPrice: 2500,
			Status: domain.OrderStatusInProgress, FirewoodItems: []domain.FirewoodOrderItem{{Kind: "split", VolumeM3: 4, Price: 3200}}}
		if err := createOrderTx(ctx, tx, orgID, &first, []domain.OrderItem{{BoardID: boards[0].ID, Count: 20, Price: *boards[0].PricePerM3}}); err != nil {
			return err
		}
		if _, err := r.completeOrderTx(ctx, tx, orgID, first.ID, actorID, first.UpdatedAt); err != nil {
			return err
		}
		if _, err := addPaymentTx(ctx, tx, orgID, first.ID, 15000, "Аванс по безналу", actorID); err != nil {
			return err
		}

		second := domain.Order{MasterID: actorID, ContractorID: store.ID, Status: domain.OrderStatusInProgress}
		return createOrderTx(ctx, tx, orgID, &second, []domain.OrderItem{
			{BoardID: boards[1].ID, Count: 30, Price: *boards[1].PricePerM3},
			{BoardID: boards[2].ID, Count: 5, Price: *boards[2].PricePerM3},
		})
	})
}

func seedDemoProduction(ctx context.Context, tx pgx.Tx, orgID, actorID, supplierID, carrierID int64) ([]domain.Board, error) {
	now := time.Now()
	today, yesterday := now.Format(time.DateOnly), now.AddDate(0, 0, -1).Format(time.DateOnly)
	pine := domain.LogArrival{SupplierID: supplierID, CarrierID: carrierID, TruckNumber: "А450КХ196", ArrivalDate: yesterday, CreatedBy: actorID}
	pineLogs := []domain.LogItem{
		{LengthMM: 6000, DiameterMM: 220, Species: "Сосна", Count: 20, VolumeM3: 5.600},
		{LengthMM: 6000, DiameterMM: 260, Species: "Сосна", Count: 15, VolumeM3: 5.850},
	}
	if err := createLogArrivalTx(ctx, tx, orgID, &pine, pineLogs); err != nil {
		return nil, err
	}
	spruce := domain.LogArrival{SupplierID: supplierID, CarrierID: carrierID, TruckNumber: "В712МН196", ArrivalDate: today, CreatedBy: actorID}
	if err := createLogArrivalTx(ctx, tx, orgID, &spruce, []domain.LogItem{
		{LengthMM: 6000, DiameterMM: 240, Species: "Ель", Count: 12, VolumeM3: 3.960},
	}); err != nil {
		return nil, err
	}

	if err := ensureFirewoodSettings(ctx, tx, orgID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO firewood_arrivals (organization_id, supplier_id, carrier_id, truck_number, volume_m3, arrival_date, created_by, batch_number)
		VALUES ($1, $2, $3, 'К805ОР196', 18, $4::date, $5, 1)`, orgID, supplierID, carrierID, yesterday, actorID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO firewood_processing (organization_id, kind, volume_m3, coefficient, raw_m3, performer, date, comment, created_by, batch_number)
		SELECT s.organization_id, s.kind, p.volume, s.coefficient, p.volume * s.coefficient, 'Бригада переработки', $2::date, 'Берёзовые дрова', $3, p.batch_number
		FROM firewood_settings s JOIN (VALUES ('split', 10.000, 1), ('round', 6.000, 2)) AS p(kind, volume, batch_number) USING (kind)
		WHERE s.organization_id = $1`, orgID, today, actorID); err != nil {
		return nil, err
	}

	widePrice, narrowPrice, beamPrice := 18500.0, 16000.0, 19000.0
	boards := []domain.Board{
		{HeightMM: 50, WidthMM: 150, LengthMM: 6000, Species: "Сосна", Grade: "1", Count: 50, VolumeM3: 2.250, PricePerM3: &widePrice},
		{HeightMM: 25, WidthMM: 100, LengthMM: 6000, Species: "Сосна", Grade: "1", Count: 80, VolumeM3: 1.200, PricePerM3: &narrowPrice},
		{HeightMM: 100, WidthMM: 100, LengthMM: 6000, Species: "Сосна", Grade: "1", Count: 10, VolumeM3: 0.600, PricePerM3: &beamPrice},
	}
	sawing := domain.SawingOperation{WorkerID: actorID, Date: today}
	if err := createSawingOperationTx(ctx, tx, orgID, &sawing, []domain.SawedLog{
		{LogID: &pineLogs[0].ID, Count: pineLogs[0].Count},
	}, boards); err != nil {
		return nil, err
	}
	return boards, nil
}

func (r *Repository) DeleteOrder(ctx context.Context, orgID int64, id int64) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := r.lockNumbering(ctx, tx, orgID); err != nil {
			return err
		}
		var status domain.OrderStatus
		if err := tx.QueryRow(ctx, `SELECT status FROM orders WHERE organization_id = $1 AND id=$2 FOR UPDATE`, orgID, id).Scan(&status); err != nil {
			return err
		}
		if status == domain.OrderStatusCompleted {
			// По тому же ключу синхронизируются отгрузки и изменение остатка дров.
			if err := lockFirewood(ctx, tx, orgID); err != nil {
				return err
			}
			var saleID int64
			err := tx.QueryRow(ctx, `SELECT id FROM sales WHERE organization_id = $1 AND order_id=$2 FOR UPDATE`, orgID, id).Scan(&saleID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrOrderSaleLink
			}
			if err != nil {
				return err
			}
			if err := reverseSale(ctx, tx, orgID, saleID); err != nil {
				return err
			}
		}
		// Вместе с заказом каскадно удаляются позиции, оплаты и списание готовых дров.
		if _, err := tx.Exec(ctx, `DELETE FROM orders WHERE organization_id = $1 AND id=$2`, orgID, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE organizations
			SET last_order_number = (SELECT COALESCE(MAX(order_number), 0) FROM orders WHERE organization_id = $1)
			WHERE id = $1`, orgID)
		return err
	})
}

func (r *Repository) DeleteSale(ctx context.Context, orgID int64, id int64) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := r.lockNumbering(ctx, tx, orgID); err != nil {
			return err
		}
		var orderSale bool
		if err := tx.QueryRow(ctx, `SELECT order_id IS NOT NULL OR legacy_order_sale FROM sales WHERE organization_id = $1 AND id=$2 FOR UPDATE`, orgID, id).Scan(&orderSale); err != nil {
			return err
		}
		if orderSale {
			return fmt.Errorf("%w: удалите заказ, чтобы отменить связанную продажу", ErrOperationInUse)
		}
		return reverseSale(ctx, tx, orgID, id)
	})
}

func reverseSale(ctx context.Context, tx pgx.Tx, orgID int64, id int64) error {
	// Для возврата берём фактически списанные объёмы, сохранённые в чеке.
	if _, err := tx.Exec(ctx, `SELECT b.id FROM boards b
		WHERE b.organization_id = $1 AND b.id IN (SELECT board_id FROM sale_boards WHERE organization_id = $1 AND sale_id=$2)
		ORDER BY b.id FOR UPDATE`, orgID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE boards b SET count=b.count+s.count, volume_m3=b.volume_m3+s.volume
		FROM (SELECT board_id, SUM(count) AS count, SUM(COALESCE(stock_volume_m3, volume_m3)) AS volume
		      FROM sale_boards WHERE organization_id = $1 AND sale_id=$2 GROUP BY board_id) s WHERE b.organization_id = $1 AND b.id=s.board_id`, orgID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE log_items l SET remaining_count=l.remaining_count+a.count, remaining_volume_m3=l.remaining_volume_m3+a.volume_m3
		FROM (SELECT log_id,SUM(count) AS count,SUM(volume_m3) AS volume_m3 FROM sale_logs
		WHERE organization_id=$1 AND sale_id=$2 GROUP BY log_id) a
		WHERE l.organization_id=$1 AND l.id=a.log_id`, orgID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE poles p SET count=p.count+a.count
		FROM (SELECT pole_id,SUM(count) AS count FROM sale_poles WHERE organization_id=$1 AND sale_id=$2 GROUP BY pole_id) a
		WHERE p.organization_id=$1 AND p.id=a.pole_id`, orgID, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM sales WHERE organization_id = $1 AND id=$2`, orgID, id)
	return err
}

func (r *Repository) DeleteLogArrival(ctx context.Context, orgID int64, id int64) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := r.lockNumbering(ctx, tx, orgID); err != nil {
			return err
		}
		var arrivalID int64
		if err := tx.QueryRow(ctx, `SELECT id FROM log_arrivals WHERE organization_id = $1 AND id=$2 FOR UPDATE`, orgID, id).Scan(&arrivalID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT id FROM log_items WHERE organization_id = $1 AND arrival_id=$2 ORDER BY id FOR UPDATE`, orgID, id); err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM log_items li WHERE li.organization_id = $1 AND li.arrival_id=$2 AND (
			    li.remaining_count <> li.count OR li.remaining_volume_m3 <> li.volume_m3
			    OR EXISTS (SELECT 1 FROM order_logs a WHERE a.organization_id=$1 AND a.log_id=li.id)
			    OR EXISTS (SELECT 1 FROM sale_logs a WHERE a.organization_id=$1 AND a.log_id=li.id)
			    OR EXISTS (SELECT 1 FROM pole_operations p WHERE p.organization_id=$1 AND p.log_id=li.id)
			    OR EXISTS (SELECT 1 FROM sawed_logs sl WHERE sl.organization_id = $1 AND sl.log_id=li.id))
		)`, orgID, id).Scan(&used); err != nil {
			return err
		}
		if used {
			return fmt.Errorf("%w: брёвна из прихода используются в заказе или уже израсходованы", ErrOperationInUse)
		}
		_, err := tx.Exec(ctx, `DELETE FROM log_arrivals WHERE organization_id = $1 AND id=$2`, orgID, id)
		return err
	})
}

func (r *Repository) DeleteSawing(ctx context.Context, orgID int64, id int64) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := r.lockNumbering(ctx, tx, orgID); err != nil {
			return err
		}
		var expected int64
		if err := tx.QueryRow(ctx, `SELECT jsonb_array_length(produced_boards) FROM sawing_operations
			WHERE organization_id=$1 AND id=$2 FOR UPDATE`, orgID, id).Scan(&expected); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT id FROM boards WHERE organization_id = $1 AND sawing_id=$2 ORDER BY id FOR UPDATE`, orgID, id); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `DELETE FROM boards b USING sawing_operations so,
			LATERAL jsonb_to_recordset(so.produced_boards) initial(id bigint, count int, volume_m3 numeric)
			WHERE so.organization_id=$1 AND so.id=$2 AND b.organization_id=so.organization_id AND b.sawing_id=so.id
				AND b.id=initial.id AND b.count=initial.count AND b.volume_m3=initial.volume_m3
				AND NOT EXISTS (SELECT 1 FROM sale_boards WHERE organization_id=$1 AND board_id=b.id)
				AND NOT EXISTS (SELECT 1 FROM order_boards WHERE organization_id=$1 AND board_id=b.id)
				AND NOT EXISTS (SELECT 1 FROM stock_adjustments WHERE organization_id=$1 AND kind='board' AND item_id=b.id)`, orgID, id)
		if err != nil {
			return err
		}
		if expected == 0 || result.RowsAffected() != expected {
			return fmt.Errorf("%w: доски из распила уже изменены, проданы или добавлены в заказ", ErrOperationInUse)
		}
		if _, err := tx.Exec(ctx, `SELECT li.id FROM log_items li
			WHERE li.organization_id = $1 AND li.id IN (SELECT log_id FROM sawed_logs WHERE organization_id = $1 AND sawing_id=$2) ORDER BY li.id FOR UPDATE`, orgID, id); err != nil {
			return err
		}
		// Только точные дельты. Если после частичного распила без списания
		// штук израсходовали все брёвна, сначала нужно отменить поздний расход.
		var complete bool
		err = tx.QueryRow(ctx, `WITH restored AS (
			SELECT log_id, SUM(consumed_volume_m3) AS volume, SUM(consumed_count) AS pieces,
				BOOL_AND(consumed_count IS NOT NULL AND consumed_volume_m3 IS NOT NULL) AS exact
			FROM sawed_logs WHERE organization_id=$1 AND sawing_id=$2 GROUP BY log_id
		), updated AS (
			UPDATE log_items li SET
				remaining_volume_m3=li.remaining_volume_m3+r.volume,
				remaining_count=li.remaining_count+r.pieces
			FROM restored r WHERE li.organization_id=$1 AND li.id=r.log_id AND r.exact
				AND li.remaining_count+r.pieces BETWEEN 1 AND li.count
				AND li.remaining_volume_m3+r.volume > 0 AND li.remaining_volume_m3+r.volume <= li.volume_m3
			RETURNING li.id
		)
		SELECT EXISTS (SELECT FROM restored) AND (SELECT COUNT(*) FROM restored)=(SELECT COUNT(*) FROM updated)`,
			orgID, id).Scan(&complete)
		if err != nil {
			return err
		}
		if !complete {
			return fmt.Errorf("%w: нельзя точно восстановить брёвна. Проверьте корректировки и сначала отмените более поздние распилы этой позиции", ErrOperationInUse)
		}
		_, err = tx.Exec(ctx, `DELETE FROM sawing_operations WHERE organization_id = $1 AND id=$2`, orgID, id)
		return err
	})
}

func sameBoardGeometry(a, b domain.Board) bool {
	return a.HeightMM == b.HeightMM && a.WidthMM == b.WidthMM && a.LengthMM == b.LengthMM && a.Species == b.Species
}

func sameBoardPrice(a, b *float64) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

func (r *Repository) UpdateBoard(ctx context.Context, orgID int64, b, expected domain.Board, actorID int64, reason string) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := lockOrgShare(ctx, tx, orgID); err != nil {
			return err
		}
		old, err := boardForAdjustment(ctx, tx, orgID, b.ID)
		if err != nil {
			return err
		}
		if expected.BoardType == "" {
			expected.BoardType = old.BoardType
		}
		if old.Count != expected.Count || old.VolumeM3 != expected.VolumeM3 ||
			old.BoardType != expected.BoardType || !sameBoardGeometry(old, expected) ||
			old.Grade != expected.Grade || !sameBoardPrice(old.PricePerM3, expected.PricePerM3) {
			return ErrStockChanged
		}
		if b.BoardType != "" && b.BoardType != old.BoardType {
			return fmt.Errorf("%w: для другого вида доски создайте новую позицию", ErrInvalidAmount)
		}
		b.BoardType = old.BoardType
		if !sameBoardGeometry(b, old) {
			var used bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM order_boards WHERE organization_id=$1 AND board_id=$2)
				OR EXISTS (SELECT 1 FROM sale_boards WHERE organization_id=$1 AND board_id=$2)`, orgID, b.ID).Scan(&used); err != nil {
				return err
			}
			if used {
				return fmt.Errorf("%w: нельзя менять породу и размеры доски из заказа или продажи. Создайте новую позицию", ErrOperationInUse)
			}
		}
		switch {
		case b.BoardType == domain.BoardTypeEdged && b.WidthMM <= 0:
			return fmt.Errorf("%w: укажите ширину обрезной доски", ErrInvalidAmount)
		case b.Count == 0:
			if b.BoardType == domain.BoardTypeUnedged && b.VolumeM3 != 0 {
				return fmt.Errorf("%w: при нулевом количестве объём тоже должен быть нулевым", ErrInvalidAmount)
			}
			b.VolumeM3 = 0
		default:
			if err := b.NormalizeVolume(); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidAmount, err)
			}
		}
		b.PositionNumber = old.PositionNumber
		sameSpec := sameBoardGeometry(b, old) && b.Grade == old.Grade
		samePrice := sameBoardPrice(old.PricePerM3, b.PricePerM3)
		if sameSpec && samePrice && b.Count == old.Count && b.VolumeM3 == old.VolumeM3 {
			return nil
		}
		label := boardLabel(b)
		if !sameSpec {
			label = boardLabel(old) + " → " + label
		}
		if !samePrice {
			label += " · цена за м³ " + priceLabel(old.PricePerM3) + " → " + priceLabel(b.PricePerM3)
		}
		if _, err := tx.Exec(ctx, `UPDATE boards SET species=$3, grade=$4, height_mm=$5, width_mm=$6,
			length_mm=$7, count=$8, volume_m3=$9, price_per_m3=$10 WHERE organization_id = $1 AND id=$2`,
			orgID, b.ID, b.Species, b.Grade, b.HeightMM, b.WidthMM, b.LengthMM, b.Count, b.VolumeM3, b.PricePerM3); err != nil {
			return err
		}
		return saveStockAdjustment(ctx, tx, orgID, &domain.StockAdjustment{
			Kind: "board", ItemID: b.ID, ItemLabel: label, CreatedBy: actorID, Reason: "other", Note: reason,
			BeforeCount: &old.Count, BeforeVolume: &old.VolumeM3, AfterCount: &b.Count, AfterVolume: &b.VolumeM3,
		})
	})
}

func priceLabel(price *float64) string {
	if price == nil {
		return "не указана"
	}
	return fmt.Sprintf("%.2f ₽", *price)
}
