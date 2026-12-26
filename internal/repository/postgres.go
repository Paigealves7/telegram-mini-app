package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"telegram-mini-app/internal/domain"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) GetContractors(ctx context.Context, orgID int64) ([]domain.Contractor, error) {
	query := `SELECT id, name, is_supplier, is_carrier, is_client, is_active FROM contractors WHERE organization_id = $1 ORDER BY id DESC`
	rows, err := r.db.Query(ctx, query, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return pgx.CollectRows(rows, pgx.RowToStructByName[domain.Contractor])
}

// CreateContractor добавляет контрагента без разбора по типам (подходит всем ролям).
func (r *Repository) CreateContractor(ctx context.Context, orgID int64, name string) (*domain.Contractor, error) {
	return r.CreateContractorTyped(ctx, orgID, name, true, true, true)
}

func (r *Repository) CreateContractorTyped(ctx context.Context, orgID int64, name string, supplier, carrier, client bool) (*domain.Contractor, error) {
	tx, err := r.beginOrgWrite(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	query := `INSERT INTO contractors (organization_id, name, is_supplier, is_carrier, is_client) VALUES ($1, $2, $3, $4, $5)
		RETURNING id, name, is_supplier, is_carrier, is_client, is_active`
	var c domain.Contractor
	err = tx.QueryRow(ctx, query, orgID, name, supplier, carrier, client).
		Scan(&c.ID, &c.Name, &c.IsSupplier, &c.IsCarrier, &c.IsClient, &c.IsActive)
	if err != nil {
		return nil, err
	}
	return &c, tx.Commit(ctx)
}

// UpdateContractor меняет название, типы и признак «скрыт». Возвращает false, если контрагента нет.
func (r *Repository) UpdateContractor(ctx context.Context, orgID int64, id int64, name string, supplier, carrier, client, active bool) (bool, error) {
	tx, err := r.beginOrgWrite(ctx, orgID)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE contractors SET name = $3, is_supplier = $4, is_carrier = $5, is_client = $6, is_active = $7 WHERE organization_id = $1 AND id = $2`,
		orgID, id, name, supplier, carrier, client, active)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, tx.Commit(ctx)
}

var ErrContractorInUse = errors.New("у контрагента есть приходы, продажи или заказы: скройте его вместо удаления")

// DeleteContractor удаляет контрагента, только если на него нет ссылок. Возвращает false, если его нет.
func (r *Repository) DeleteContractor(ctx context.Context, orgID int64, id int64) (bool, error) {
	tx, err := r.beginOrgWrite(ctx, orgID)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM contractors WHERE organization_id = $1 AND id = $2`, orgID, id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return false, ErrContractorInUse
		}
		return false, err
	}
	return tag.RowsAffected() > 0, tx.Commit(ctx)
}

var ErrDeletedUser = errors.New("этот аккаунт удалён")

type userRowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func nextUserID(ctx context.Context, db userRowQuerier) (int64, error) {
	var id int64
	for {
		if err := db.QueryRow(ctx, `SELECT nextval(pg_get_serial_sequence('users','id'))`).Scan(&id); err != nil {
			return 0, err
		}
		// Новый аккаунт не должен случайно получить зарезервированный ID.
		if !(domain.User{ID: id}).IsSuperAdmin() {
			return id, nil
		}
	}
}

func (r *Repository) CreateUser(ctx context.Context, username, passwordHash string, role domain.Role) (*domain.User, error) {
	id, err := nextUserID(ctx, r.db)
	if err != nil {
		return nil, err
	}
	query := `
		INSERT INTO users (id, username, password_hash, role)
		SELECT $1::bigint, $2::text, $3::text, $4::role
		RETURNING id, username, role, created_at`
	var user domain.User
	err = r.db.QueryRow(ctx, query, id, username, passwordHash, role).Scan(&user.ID, &user.Username, &user.Role, &user.CreatedAt)
	return &user, err
}

func (r *Repository) GetUserByUsername(ctx context.Context, username string) (*domain.User, error) {
	query := `SELECT id, COALESCE(login_alias, username), password_hash, role, created_at, password_version FROM users WHERE COALESCE(login_alias, username) = $1`
	var user domain.User
	err := r.db.QueryRow(ctx, query, username).Scan(&user.ID, &user.Username, &user.PasswordHash, &user.Role, &user.CreatedAt, &user.PasswordVersion)
	return &user, err
}

// journalSearchPattern возвращает шаблон для поиска буквального фрагмента.
func journalSearchPattern(search []string) string {
	if len(search) == 0 {
		return ""
	}
	q := strings.TrimSpace(search[0])
	if q == "" {
		return ""
	}
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
}

func journalMatchesUnedged(search []string) bool {
	return len(search) > 0 && strings.Contains("необрезная доска", strings.ToLower(strings.TrimSpace(search[0])))
}

// journalBoardMatch используется в запросах, где у доски псевдоним b.
const journalBoardMatch = `(
	b.height_mm::text ILIKE $4 OR NULLIF(b.width_mm, 0)::text ILIKE $4 OR b.length_mm::text ILIKE $4
	OR concat_ws('×', NULLIF(b.width_mm, 0), b.height_mm, b.length_mm) ILIKE regexp_replace($4, '[xXхХ×[:space:]]+', '×', 'g')
	OR concat_ws('×', b.height_mm, NULLIF(b.width_mm, 0), b.length_mm) ILIKE regexp_replace($4, '[xXхХ×[:space:]]+', '×', 'g')
	OR (b.board_type = 'unedged' AND $5)
)`

// GetLogArrivals returns log arrivals and their tally items.
func (r *Repository) GetLogArrivals(ctx context.Context, orgID int64, limit, offset int, search ...string) ([]domain.LogArrival, error) {
	rows, err := r.db.Query(ctx, `
		SELECT la.id, la.batch_number, COALESCE(la.supplier_id, 0), COALESCE(la.carrier_id, 0), la.truck_number, la.arrival_date::text, COALESCE(la.created_by, 0), la.created_at
		FROM log_arrivals la
		WHERE la.organization_id = $1
			AND ($4 = '' OR ('Поступление №' || la.batch_number::text) ILIKE $4 OR la.truck_number ILIKE $4
				OR EXISTS (
					SELECT 1 FROM contractors c
					WHERE c.organization_id = la.organization_id
						AND c.id IN (la.supplier_id, la.carrier_id) AND c.name ILIKE $4
				)
				OR EXISTS (
					SELECT 1 FROM log_items li WHERE li.organization_id = la.organization_id AND li.arrival_id = la.id
						AND (li.species ILIKE $4 OR li.diameter_mm::text ILIKE $4
							OR ('Ø' || li.diameter_mm::text) ILIKE $4)
				))
		ORDER BY la.arrival_date DESC, la.created_at DESC, la.id DESC LIMIT $2 OFFSET $3`, orgID, limit, offset, journalSearchPattern(search))
	if err != nil {
		return nil, err
	}
	arrivals := make([]domain.LogArrival, 0)
	for rows.Next() {
		var arrival domain.LogArrival
		if err := rows.Scan(&arrival.ID, &arrival.BatchNumber, &arrival.SupplierID, &arrival.CarrierID, &arrival.TruckNumber, &arrival.ArrivalDate, &arrival.CreatedBy, &arrival.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		arrivals = append(arrivals, arrival)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for i := range arrivals {
		items, err := r.db.Query(ctx, `
			SELECT id, position_number, arrival_id, length_mm, diameter_mm, species, count, volume_m3
			FROM log_items WHERE organization_id = $1 AND arrival_id = $2 ORDER BY id`, orgID, arrivals[i].ID)
		if err != nil {
			return nil, err
		}
		arrivals[i].Items = make([]domain.LogItem, 0)
		for items.Next() {
			var item domain.LogItem
			if err := items.Scan(&item.ID, &item.PositionNumber, &item.ArrivalID, &item.LengthMM, &item.DiameterMM, &item.Species, &item.Count, &item.VolumeM3); err != nil {
				items.Close()
				return nil, err
			}
			item.BatchNumber = arrivals[i].BatchNumber
			arrivals[i].Items = append(arrivals[i].Items, item)
		}
		if err := items.Err(); err != nil {
			items.Close()
			return nil, err
		}
		items.Close()
	}
	return arrivals, nil
}

func (r *Repository) CreateLogArrival(ctx context.Context, orgID int64, arrival *domain.LogArrival, items []domain.LogItem) (*domain.LogArrival, error) {
	type logDimensions struct {
		species    string
		lengthMM   int
		diameterMM int
	}
	grouped := make([]domain.LogItem, 0, len(items))
	groupIndex := make(map[logDimensions]int, len(items))
	for _, item := range items {
		item.Species = strings.TrimSpace(item.Species)
		key := logDimensions{species: item.Species, lengthMM: item.LengthMM, diameterMM: item.DiameterMM}
		if i, ok := groupIndex[key]; ok {
			grouped[i].Count += item.Count
			grouped[i].VolumeM3 += item.VolumeM3
			continue
		}
		groupIndex[key] = len(grouped)
		grouped = append(grouped, item)
	}

	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	if err := createLogArrivalTx(ctx, tx, orgID, arrival, grouped); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	arrival.Items = grouped
	return arrival, nil
}

func createLogArrivalTx(ctx context.Context, tx pgx.Tx, orgID int64, arrival *domain.LogArrival, items []domain.LogItem) error {
	arrivalQuery := `
		INSERT INTO log_arrivals (organization_id, supplier_id, carrier_id, truck_number, arrival_date, created_by, batch_number)
		VALUES ($1, $2, $3, $4, $5, $6, (SELECT COALESCE(MAX(batch_number), 0) + 1 FROM log_arrivals WHERE organization_id = $1))
		RETURNING id, batch_number, created_at`
	if err := tx.QueryRow(ctx, arrivalQuery, orgID, arrival.SupplierID, arrival.CarrierID, arrival.TruckNumber, arrival.ArrivalDate, arrival.CreatedBy).Scan(&arrival.ID, &arrival.BatchNumber, &arrival.CreatedAt); err != nil {
		return err
	}

	itemQuery := `INSERT INTO log_items (organization_id, arrival_id, length_mm, diameter_mm, species, count, volume_m3, position_number)
		VALUES ($1, $2, $3, $4, $5, $6, $7, (SELECT COALESCE(MAX(position_number), 0) + 1 FROM log_items WHERE organization_id = $1))
		RETURNING id, position_number`
	for i := range items {
		item := &items[i]
		item.ArrivalID = arrival.ID
		item.BatchNumber = arrival.BatchNumber
		item.VolumeM3 = round3(item.VolumeM3)
		if err := tx.QueryRow(ctx, itemQuery, orgID, arrival.ID, item.LengthMM, item.DiameterMM, item.Species, item.Count, item.VolumeM3).Scan(&item.ID, &item.PositionNumber); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) CreateSawingOperation(ctx context.Context, orgID int64, op *domain.SawingOperation, sawedLogs []domain.SawedLog, producedBoards []domain.Board) (*domain.SawingOperation, error) {
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	if err := createSawingOperationTx(ctx, tx, orgID, op, sawedLogs, producedBoards); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	op.Logs = sawedLogs
	op.Boards = producedBoards
	op.CalculateTotals()
	return op, nil
}

func createSawingOperationTx(ctx context.Context, tx pgx.Tx, orgID int64, op *domain.SawingOperation, sawedLogs []domain.SawedLog, producedBoards []domain.Board) error {
	if len(sawedLogs) == 0 || len(producedBoards) == 0 {
		return fmt.Errorf("%w: добавьте сырьё и выпущенные доски", ErrInvalidSawing)
	}
	var inputLitres, outputLitres int64
	for i := range producedBoards {
		b := &producedBoards[i]
		if err := b.NormalizeVolume(); err != nil {
			return fmt.Errorf("%w: доски, позиция %d: %v", ErrInvalidSawing, i+1, err)
		}
		outputLitres += domain.Litres(b.VolumeM3)
	}
	sawingQuery := `INSERT INTO sawing_operations (organization_id, worker_id, date, batch_number)
		VALUES ($1, $2, $3, (SELECT COALESCE(MAX(batch_number), 0) + 1 FROM sawing_operations WHERE organization_id = $1))
		RETURNING id, batch_number, created_at`
	if err := tx.QueryRow(ctx, sawingQuery, orgID, op.WorkerID, op.Date).Scan(&op.ID, &op.BatchNumber, &op.CreatedAt); err != nil {
		return err
	}

	logQuery := `INSERT INTO sawed_logs (organization_id, sawing_id, log_id, volume_m3, consumed_count, consumed_volume_m3)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`
	logIDs := make([]int64, 0, len(sawedLogs))
	seen := make(map[int64]bool, len(sawedLogs))
	for _, item := range sawedLogs {
		if item.LogID == nil || *item.LogID <= 0 {
			return ErrLogNotFound
		}
		if seen[*item.LogID] {
			return fmt.Errorf("%w: позиция брёвен выбрана дважды", ErrInvalidSawing)
		}
		seen[*item.LogID] = true
		logIDs = append(logIDs, *item.LogID)
	}
	if _, err := tx.Exec(ctx, `SELECT id FROM log_items WHERE organization_id = $1 AND id = ANY($2) ORDER BY id FOR UPDATE`, orgID, logIDs); err != nil {
		return err
	}
	for i := range sawedLogs {
		item := &sawedLogs[i]
		logID := *item.LogID

		var remVol float64
		var remCount int
		err := tx.QueryRow(ctx, `SELECT remaining_volume_m3, remaining_count FROM log_items WHERE organization_id = $1 AND id = $2`, orgID, logID).Scan(&remVol, &remCount)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrLogNotFound
			}
			return err
		}
		newVol, newCount, err := consumeLog(remVol, remCount, item.Count, item.VolumeM3)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE log_items SET remaining_volume_m3 = $2, remaining_count = $3 WHERE organization_id = $1 AND id = $4`, orgID, newVol, newCount, logID); err != nil {
			return err
		}

		item.SawingID = op.ID
		usedLitres := domain.Litres(remVol) - domain.Litres(newVol)
		item.Count, item.VolumeM3 = remCount-newCount, domain.M3(usedLitres)
		inputLitres += usedLitres
		err = tx.QueryRow(ctx, logQuery, orgID, op.ID, logID, item.VolumeM3, item.Count, item.VolumeM3).Scan(&item.ID)
		if err != nil {
			return err
		}
	}

	if err := validateSawingYield(inputLitres, outputLitres); err != nil {
		return err
	}
	if err := insertBoardsTx(ctx, tx, orgID, producedBoards, &op.ID, nil); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE sawing_operations SET produced_boards=$3 WHERE organization_id=$1 AND id=$2`,
		orgID, op.ID, producedBoards)
	return err
}

// Оба источника используют единую нумерацию под блокировкой организации.
func insertBoardsTx(ctx context.Context, tx pgx.Tx, orgID int64, boards []domain.Board, sawingID, receiptID *int64) error {
	const boardQuery = `INSERT INTO boards (organization_id, height_mm, width_mm, length_mm, species, grade, count, volume_m3, price_per_m3, sawing_id, receipt_id, board_type, position_number)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, (SELECT COALESCE(MAX(position_number), 0) + 1 FROM boards WHERE organization_id = $1))
		RETURNING id, position_number`
	for i := range boards {
		b := &boards[i]
		err := tx.QueryRow(ctx, boardQuery, orgID, b.HeightMM, b.WidthMM, b.LengthMM, b.Species, b.Grade,
			b.Count, b.VolumeM3, b.PricePerM3, sawingID, receiptID, b.BoardType).Scan(&b.ID, &b.PositionNumber)
		if err != nil {
			return err
		}
	}
	return nil
}

var (
	ErrSawingYieldExceedsInput = errors.New("объём досок превышает объём распиленного сырья")
	ErrInsufficientStock       = errors.New("недостаточно товара на складе")
	ErrBoardNotFound           = errors.New("доска не найдена на складе")
	ErrBoardEmpty              = errors.New("этой позиции нет на складе")
	ErrOrderNotFound           = errors.New("заказ не найден")
	ErrOrderClosed             = errors.New("заказ уже завершен или отменен")
	ErrOrderHasPayments        = errors.New("Сначала удалите принятые оплаты по заказу")
	ErrInvalidOrderStatus      = errors.New("допустимые статусы: «В работе» и «Отменён»")
	ErrOrderEmpty              = errors.New("невозможно завершить пустой заказ")
)

func validateSawingYield(inputLitres, outputLitres int64) error {
	if outputLitres > inputLitres {
		return ErrSawingYieldExceedsInput
	}
	return nil
}

// GetSales returns sales history with their line items.
func (r *Repository) GetSales(ctx context.Context, orgID int64, limit, offset int, search ...string) ([]domain.Sale, error) {
	rows, err := r.db.Query(ctx, `
		SELECT s.id, s.sale_number, s.contractor_id, s.truck_number, s.delivery_price, s.extra_price, s.total_volume,
		       s.total_price, COALESCE(s.created_by, 0), s.created_at, s.order_id,
		       (s.order_id IS NOT NULL OR s.legacy_order_sale), COALESCE(o.order_number, 0),
		       (SELECT jsonb_agg(jsonb_build_object('kind', f.kind, 'volume_m3', f.volume_m3, 'price', f.price) ORDER BY f.id)
		        FROM order_firewood f WHERE f.organization_id = s.organization_id AND f.order_id = s.order_id),
		       (SELECT jsonb_agg(a ORDER BY a.id) FROM sale_logs a WHERE a.organization_id=s.organization_id AND a.sale_id=s.id),
		       (SELECT jsonb_agg(a ORDER BY a.id) FROM sale_poles a WHERE a.organization_id=s.organization_id AND a.sale_id=s.id)
		FROM sales s
		LEFT JOIN orders o ON o.organization_id = s.organization_id AND o.id = s.order_id
		WHERE s.organization_id = $1
			AND ($4 = '' OR ('Продажа №' || s.sale_number::text) ILIKE $4 OR s.truck_number ILIKE $4
				OR ('Заказ №' || o.order_number::text) ILIKE $4
				OR EXISTS (SELECT 1 FROM sale_logs a WHERE a.organization_id=s.organization_id AND a.sale_id=s.id
					AND concat_ws(' ','Брёвна бревно',a.species,a.length_mm,a.diameter_mm) ILIKE $4)
				OR EXISTS (SELECT 1 FROM sale_poles a WHERE a.organization_id=s.organization_id AND a.sale_id=s.id
					AND concat_ws(' ','Столбы',a.species,a.length_mm,a.diameter_mm) ILIKE $4)
				OR EXISTS (
					SELECT 1 FROM contractors c
					WHERE c.organization_id = s.organization_id AND c.id = s.contractor_id AND c.name ILIKE $4
				)
				OR EXISTS (
					SELECT 1 FROM sale_boards b
					WHERE b.organization_id = s.organization_id AND b.sale_id = s.id
						AND (b.species ILIKE $4 OR b.grade ILIKE $4 OR `+journalBoardMatch+`)
				)
				OR EXISTS (
					SELECT 1 FROM order_firewood f
					WHERE f.organization_id = s.organization_id AND f.order_id = s.order_id
						AND (CASE WHEN f.kind = 'split' THEN 'Дрова колотые' ELSE 'Дрова чурбаки пиленые' END) ILIKE $4
				))
		ORDER BY s.created_at DESC, s.id DESC LIMIT $2 OFFSET $3`, orgID, limit, offset, journalSearchPattern(search), journalMatchesUnedged(search))
	if err != nil {
		return nil, err
	}
	sales := make([]domain.Sale, 0)
	for rows.Next() {
		var sale domain.Sale
		if err := rows.Scan(&sale.ID, &sale.SaleNumber, &sale.ContractorID, &sale.TruckNumber, &sale.DeliveryPrice, &sale.ExtraPrice, &sale.TotalVolume, &sale.TotalPrice, &sale.CreatedBy, &sale.CreatedAt, &sale.OrderID, &sale.IsOrderSale, &sale.OrderNumber, &sale.FirewoodItems, &sale.LogItems, &sale.PoleItems); err != nil {
			rows.Close()
			return nil, err
		}
		sales = append(sales, sale)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range sales {
		sales[i].Items, err = saleItems(ctx, r.db, orgID, sales[i].ID)
		if err != nil {
			return nil, err
		}
	}
	return sales, nil
}

// Показываем одну строку по каждой цене. Номер партии сохраняется только
// если все части относятся к одной и той же складской позиции.
func saleItems(ctx context.Context, db orderQuerier, orgID, saleID int64) ([]domain.SaleItem, error) {
	rows, err := db.Query(ctx, `
		SELECT MIN(id), sale_id,
			CASE WHEN MIN(board_id) = MAX(board_id) THEN MIN(board_id) ELSE 0 END,
			CASE WHEN MIN(board_id) = MAX(board_id) THEN MIN(position_number) ELSE 0 END,
			SUM(count), SUM(volume_m3), price, species, grade, height_mm, width_mm, length_mm, board_type,
			SUM(COALESCE(line_total, ROUND(price * volume_m3, 2)))
		FROM sale_boards WHERE organization_id = $1 AND sale_id = $2
		GROUP BY sale_id, board_type, species, grade, height_mm, width_mm, length_mm, price
		ORDER BY MIN(id)`, orgID, saleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.SaleItem, 0)
	for rows.Next() {
		var item domain.SaleItem
		if err := rows.Scan(&item.ID, &item.SaleID, &item.BoardID, &item.PositionNumber, &item.Count, &item.VolumeM3, &item.Price,
			&item.Species, &item.Grade, &item.HeightMM, &item.WidthMM, &item.LengthMM, &item.BoardType, &item.LineTotal); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *Repository) CreateSale(ctx context.Context, orgID int64, sale *domain.Sale, items []domain.SaleItem) (*domain.Sale, error) {
	request := make([]domain.OrderItem, len(items))
	for i, b := range items {
		request[i] = domain.OrderItem{
			BoardID: b.BoardID, BoardType: b.BoardType, Species: b.Species, Grade: b.Grade,
			HeightMM: b.HeightMM, WidthMM: b.WidthMM, LengthMM: b.LengthMM, Count: b.Count, Price: b.Price,
		}
	}
	request, err := mergeCatalogItems(request)
	if err != nil {
		return nil, err
	}
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	sale.OrderID, sale.OrderNumber, sale.IsOrderSale = nil, 0, false
	sale.FirewoodItems = nil // Дрова списываются только через завершение заказа.
	if err := r.createSaleTx(ctx, tx, orgID, sale, request); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return sale, nil
}

// createSaleTx проводит продажу внутри уже открытой транзакции (без Commit),
// чтобы её можно было объединить с другими действиями, например с завершением заказа.
func (r *Repository) createSaleTx(ctx context.Context, tx pgx.Tx, orgID int64, sale *domain.Sale, items []domain.OrderItem) error {
	totals, err := newTradeTotals(sale.DeliveryPrice, sale.ExtraPrice, sale.FirewoodItems)
	if err != nil {
		return err
	}
	stock, err := lockBoards(ctx, tx, orgID, items)
	if err != nil {
		return err
	}
	var parts []salePart
	for i := range items {
		item := &items[i]
		var line []salePart
		if sale.OrderID == nil {
			line, err = stock.allocate(item, false)
		} else {
			line, err = stock.checkPacking(item, false)
			if item.ReadyCount < item.Count {
				return packingShortage(*item)
			}
		}
		if err != nil {
			return err
		}
		parts = append(parts, line...)
		if err := totals.add(item.Price, item.VolumeM3); err != nil {
			return err
		}
	}
	if err := priceLogs(ctx, tx, orgID, sale.LogItems, sale.OrderID != nil, &totals); err != nil {
		return err
	}
	poleParts, err := allocatePoles(ctx, tx, orgID, sale, &totals)
	if err != nil {
		return err
	}
	sale.TotalVolume, sale.TotalPrice = domain.M3(totals.litres), domain.Rubles(totals.cents)
	if sale.OrderID == nil && sale.ExpectedTotal != nil {
		if diff := totals.cents - domain.Cents(*sale.ExpectedTotal); diff < -1 || diff > 1 {
			return fmt.Errorf("%w. Сумма продажи изменилась, обновите данные и подтвердите продажу заново", ErrStockChanged)
		}
	}
	const saleQuery = `
		INSERT INTO sales (organization_id, contractor_id, truck_number, delivery_price, extra_price, total_volume, total_price, created_by, order_id, sale_number)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, (SELECT COALESCE(MAX(sale_number), 0) + 1 FROM sales WHERE organization_id = $1))
		RETURNING id, sale_number, created_at`
	err = tx.QueryRow(ctx, saleQuery, orgID, sale.ContractorID, sale.TruckNumber, sale.DeliveryPrice, sale.ExtraPrice, sale.TotalVolume, sale.TotalPrice, sale.CreatedBy, sale.OrderID).Scan(&sale.ID, &sale.SaleNumber, &sale.CreatedAt)
	if err != nil {
		return err
	}
	if err := recordTimberSale(ctx, tx, orgID, sale, poleParts); err != nil {
		return err
	}
	if len(parts) != 0 {
		if err := recordSaleParts(ctx, tx, orgID, sale.ID, parts); err != nil {
			return err
		}
	}
	if sale.OrderID == nil {
		sale.Items, err = saleItems(ctx, tx, orgID, sale.ID)
	}
	return err
}

// CompleteOrder в ОДНОЙ транзакции: блокирует заказ, проводит продажу по его позициям
// и ставит статус completed. Двойной клик или параллельный запрос второй раз не спишут склад,
// а при любой ошибке не остаётся ни продажи, ни смены статуса.
func (r *Repository) CompleteOrder(ctx context.Context, orgID int64, orderID, userID int64, expected ...time.Time) (*domain.Order, error) {
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var version time.Time
	if len(expected) > 0 {
		version = expected[0]
	}
	order, err := r.completeOrderTx(ctx, tx, orgID, orderID, userID, version)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return order, nil
}

func (r *Repository) completeOrderTx(ctx context.Context, tx pgx.Tx, orgID, orderID, userID int64, expected time.Time) (*domain.Order, error) {
	var o domain.Order
	err := scanOrder(tx.QueryRow(ctx, orderSelect+` WHERE o.organization_id = $1 AND o.id = $2 FOR UPDATE`, orgID, orderID), &o)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOrderNotFound
		}
		return nil, err
	}
	if o.Status == domain.OrderStatusCompleted || o.Status == domain.OrderStatusCanceled {
		return nil, ErrOrderClosed
	}

	if !expected.IsZero() && !expected.Equal(o.UpdatedAt) {
		return nil, ErrOrderChanged
	}

	// Для списания нужны исходные строки, а не сгруппированное представление накладной.
	o.Items, err = orderItems(ctx, tx, orgID, orderID, false)
	if err != nil {
		return nil, err
	}
	if err = lockFirewood(ctx, tx, orgID); err != nil {
		return nil, err
	}
	fwItems, err := firewoodOrderItems(ctx, tx, orgID, orderID)
	if err != nil {
		return nil, err
	}
	if err = checkFirewoodOrderStock(ctx, tx, orgID, fwItems); err != nil {
		if errors.Is(err, ErrInsufficientStock) {
			return nil, fmt.Errorf("%w: %w", ErrStockChanged, err)
		}
		return nil, err
	}
	if err := loadTimber(ctx, tx, orgID, []int64{o.ID}, map[int64]*domain.Order{o.ID: &o}); err != nil {
		return nil, err
	}
	if len(o.Items) == 0 && len(fwItems) == 0 && len(o.LogItems) == 0 && len(o.PoleItems) == 0 {
		return nil, ErrOrderEmpty
	}

	sale := &domain.Sale{
		OrderID:       &orderID,
		FirewoodItems: fwItems,
		LogItems:      append([]domain.LogTradeItem(nil), o.LogItems...),
		PoleItems:     append([]domain.PoleTradeItem(nil), o.PoleItems...),
		ContractorID:  o.ContractorID,
		TruckNumber:   "Доставка по заявке",
		DeliveryPrice: o.DeliveryPrice,
		ExtraPrice:    o.ExtraPrice,
		CreatedBy:     userID,
	}
	if err := r.createSaleTx(ctx, tx, orgID, sale, o.Items); err != nil {
		return nil, err
	}

	if domain.Cents(sale.TotalPrice) != domain.Cents(o.TotalPrice) {
		return nil, fmt.Errorf("%w: сумма продажи отличается от суммы заказа", ErrStockChanged)
	}
	o.FirewoodItems = fwItems
	if err := tx.QueryRow(ctx, `UPDATE orders SET status = $2, updated_at = NOW() WHERE organization_id = $1 AND id = $3 RETURNING updated_at`, orgID, domain.OrderStatusCompleted, orderID).Scan(&o.UpdatedAt); err != nil {
		return nil, err
	}
	o.Status = domain.OrderStatusCompleted
	o.Readiness = 100
	return &o, nil
}

func (r *Repository) CreateOrder(ctx context.Context, orgID int64, order *domain.Order, items []domain.OrderItem) (*domain.Order, error) {
	items, err := mergeCatalogItems(items)
	if err != nil {
		return nil, err
	}
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if len(order.FirewoodItems) > 0 {
		if err := lockFirewood(ctx, tx, orgID); err != nil {
			return nil, err
		}
	}

	if err := createOrderTx(ctx, tx, orgID, order, items); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	order.Items = items
	return order, nil
}

func createOrderTx(ctx context.Context, tx pgx.Tx, orgID int64, order *domain.Order, items []domain.OrderItem) error {
	totals, err := newTradeTotals(order.DeliveryPrice, order.ExtraPrice, order.FirewoodItems)
	if err != nil {
		return err
	}
	if err := domain.ValidatePDFText(order.Notes); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `UPDATE organizations
		SET last_order_number = (SELECT COALESCE(MAX(order_number), 0) + 1 FROM orders WHERE organization_id = $1)
		WHERE id = $1 RETURNING last_order_number`, orgID).Scan(&order.OrderNumber); err != nil {
		return organizationError(err)
	}
	// Проверяем данные старых записей в той же транзакции.
	const orderQuery = `INSERT INTO orders (organization_id, order_number, master_id, contractor_id, notes, delivery_price, extra_price, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, created_at, updated_at, COALESCE((SELECT name FROM contractors WHERE organization_id = $1 AND id = $4), '')`
	var client string
	if err := tx.QueryRow(ctx, orderQuery, orgID, order.OrderNumber, order.MasterID, order.ContractorID, order.Notes, order.DeliveryPrice, order.ExtraPrice, order.Status).Scan(&order.ID, &order.CreatedAt, &order.UpdatedAt, &client); err != nil {
		return err
	}
	if err := domain.ValidatePDFText(client); err != nil {
		return err
	}

	stock, err := lockBoards(ctx, tx, orgID, items)
	if err != nil {
		return err
	}
	for i := range items {
		item := &items[i]
		if err := stock.plan(item); err != nil {
			return err
		}
		if err := totals.addPlanned(*item); err != nil {
			return err
		}
		item.OrderID = order.ID
		if err := insertOrderItem(ctx, tx, orgID, item); err != nil {
			return err
		}
	}
	if err := planTimber(ctx, tx, orgID, order, &totals); err != nil {
		return err
	}
	if err := checkFirewoodOrderStock(ctx, tx, orgID, order.FirewoodItems); err != nil {
		return err
	}
	for _, p := range order.FirewoodItems {
		if _, err := tx.Exec(ctx, `INSERT INTO order_firewood(organization_id, order_id,kind,volume_m3,price) VALUES($1, $2,$3,$4,$5)`, orgID, order.ID, p.Kind, p.VolumeM3, p.Price); err != nil {
			return err
		}
	}
	order.TotalPrice, order.PaidAmount = domain.Rubles(totals.cents), 0
	order.Items = items
	updateReadiness(order, nil)
	return nil
}

const orderSelect = `SELECT o.id, o.order_number, COALESCE(o.master_id,0), o.contractor_id, COALESCE(o.notes,''),
	o.delivery_price, o.extra_price, o.status, o.created_at, o.updated_at,
	` + orderTotalExpr + `, ` + orderPaidExpr + ` FROM orders o`

func scanOrder(row pgx.Row, o *domain.Order) error {
	return row.Scan(&o.ID, &o.OrderNumber, &o.MasterID, &o.ContractorID, &o.Notes, &o.DeliveryPrice,
		&o.ExtraPrice, &o.Status, &o.CreatedAt, &o.UpdatedAt, &o.TotalPrice, &o.PaidAmount)
}

func (r *Repository) GetOrders(ctx context.Context, orgID int64, limit, offset int) ([]domain.Order, error) {
	return r.readOrders(ctx, orgID, ` ORDER BY o.id DESC LIMIT $2 OFFSET $3`, limit, offset)
}

func (r *Repository) readOrders(ctx context.Context, orgID int64, filter string, args ...any) ([]domain.Order, error) {
	// Сумма, комплектация, оплаты и доступность должны описывать один снимок.
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	query := orderSelect + ` WHERE o.organization_id = $1` + filter
	rows, err := tx.Query(ctx, query, append([]any{orgID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orders := make([]domain.Order, 0)
	for rows.Next() {
		var o domain.Order
		if err := scanOrder(rows, &o); err != nil {
			return nil, err
		}
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := loadPacking(ctx, tx, orgID, orders); err != nil {
		return nil, err
	}
	return orders, tx.Commit(ctx)
}

// Читаем журнал и расход в одном снимке БД, включая проданные и изменённые доски.
func (r *Repository) GetSawingOperations(ctx context.Context, orgID int64, limit, offset int, search ...string) ([]domain.SawingOperation, error) {
	rows, err := r.db.Query(ctx, `
		SELECT so.id, so.batch_number, COALESCE(so.worker_id, 0), to_char(so.date, 'YYYY-MM-DD'), so.created_at,
			COALESCE(NULLIF(u.display_name, ''), u.username, ''), so.produced_boards,
			raw.logs, raw.incomplete
		FROM sawing_operations so LEFT JOIN users u ON u.id = so.worker_id
		CROSS JOIN LATERAL (
			SELECT jsonb_agg(jsonb_build_object('id', sl.id, 'sawing_id', sl.sawing_id, 'log_id', sl.log_id,
				'count', sl.consumed_count, 'volume_m3', COALESCE(sl.consumed_volume_m3, sl.volume_m3)) ORDER BY sl.id)
				AS logs, COUNT(*) <> COUNT(sl.consumed_count) AS incomplete
			FROM sawed_logs sl WHERE sl.organization_id = so.organization_id AND sl.sawing_id = so.id
		) raw
		WHERE so.organization_id = $1
			AND ($4 = '' OR ('Распил №' || so.batch_number::text) ILIKE $4 OR to_char(so.date, 'YYYY-MM-DD') ILIKE $4
				OR to_char(so.date, 'DD.MM.YYYY') ILIKE $4
				OR u.display_name ILIKE $4 OR u.username ILIKE $4 OR u.tg_username ILIKE $4
				OR EXISTS (
					SELECT 1 FROM jsonb_to_recordset(so.produced_boards) b(species text, height_mm int, width_mm int, length_mm int, board_type text)
					WHERE b.species ILIKE $4 OR `+journalBoardMatch+`
				))
		ORDER BY so.date DESC, so.id DESC LIMIT $2 OFFSET $3`, orgID, limit, offset, journalSearchPattern(search), journalMatchesUnedged(search))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ops := make([]domain.SawingOperation, 0)
	for rows.Next() {
		var op domain.SawingOperation
		if err := rows.Scan(&op.ID, &op.BatchNumber, &op.WorkerID, &op.Date, &op.CreatedAt, &op.WorkerName,
			&op.Boards, &op.Logs, &op.LogsCountIncomplete); err != nil {
			return nil, err
		}
		defaultBoardTypes(op.Boards)
		op.CalculateTotals()
		ops = append(ops, op)
	}
	return ops, rows.Err()
}

func (r *Repository) GetAllBoards(ctx context.Context, orgID int64, filter domain.BoardFilter, limit, offset int) ([]domain.Board, error) {
	query := `SELECT id, position_number, height_mm, width_mm, length_mm, species, grade, count, volume_m3, price_per_m3, board_type FROM boards WHERE organization_id = $1 AND count > 0`

	args := []interface{}{orgID}
	argID := 2

	if filter.Species != "" {
		query += fmt.Sprintf(" AND species = $%d", argID)
		args = append(args, filter.Species)
		argID++
	}
	if filter.Grade != "" {
		query += fmt.Sprintf(" AND grade = $%d", argID)
		args = append(args, filter.Grade)
		argID++
	}
	if filter.HeightMM > 0 {
		query += fmt.Sprintf(" AND height_mm = $%d", argID)
		args = append(args, filter.HeightMM)
		argID++
	}
	if filter.WidthMM > 0 {
		query += fmt.Sprintf(" AND width_mm = $%d", argID)
		args = append(args, filter.WidthMM)
		argID++
	}
	if filter.LengthMM > 0 {
		query += fmt.Sprintf(" AND length_mm = $%d", argID)
		args = append(args, filter.LengthMM)
		argID++
	}

	query += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d", argID, argID+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	boards := make([]domain.Board, 0)
	for rows.Next() {
		var b domain.Board
		var price *float64

		if err := rows.Scan(&b.ID, &b.PositionNumber, &b.HeightMM, &b.WidthMM, &b.LengthMM, &b.Species, &b.Grade, &b.Count, &b.VolumeM3, &price, &b.BoardType); err != nil {
			return nil, err
		}
		b.PricePerM3 = price
		boards = append(boards, b)
	}
	return boards, rows.Err()
}

func (r *Repository) GetAllLogs(ctx context.Context, orgID int64, filter domain.LogFilter, limit, offset int) ([]domain.LogItem, error) {
	query := `SELECT li.id, li.position_number, li.arrival_id, la.batch_number, li.length_mm, li.diameter_mm, li.species, li.remaining_count, li.remaining_volume_m3
		FROM log_items li JOIN log_arrivals la ON la.organization_id = li.organization_id AND la.id = li.arrival_id
		WHERE li.organization_id = $1 AND li.remaining_volume_m3 > 0`

	args := []interface{}{orgID}
	argID := 2

	if filter.Species != "" {
		query += fmt.Sprintf(" AND li.species = $%d", argID)
		args = append(args, filter.Species)
		argID++
	}
	if filter.LengthMM > 0 {
		query += fmt.Sprintf(" AND li.length_mm = $%d", argID)
		args = append(args, filter.LengthMM)
		argID++
	}
	if filter.DiameterMM > 0 {
		query += fmt.Sprintf(" AND li.diameter_mm = $%d", argID)
		args = append(args, filter.DiameterMM)
		argID++
	}

	query += fmt.Sprintf(" ORDER BY li.id DESC LIMIT $%d OFFSET $%d", argID, argID+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	logs := make([]domain.LogItem, 0)
	for rows.Next() {
		var l domain.LogItem
		if err := rows.Scan(&l.ID, &l.PositionNumber, &l.ArrivalID, &l.BatchNumber, &l.LengthMM, &l.DiameterMM, &l.Species, &l.Count, &l.VolumeM3); err != nil {
			return nil, err
		}
		logs = append(logs, l)
	}
	return logs, rows.Err()
}

func (r *Repository) GetStatisticsSummary(ctx context.Context, orgID int64, startDate, endDate string, comparePrevious ...bool) (*domain.StatisticsSummary, error) {
	stats := &domain.StatisticsSummary{}
	var previous domain.StatisticsComparison
	withPrevious := len(comparePrevious) > 0 && comparePrevious[0]

	query := `WITH bounds AS (
		SELECT $2::date AS start_date, $3::date AS end_date
	), periods AS (
		SELECT FALSE AS is_previous, start_date, end_date FROM bounds
		UNION ALL
		SELECT TRUE, start_date - (end_date - start_date + 1), start_date - 1 FROM bounds WHERE $4::boolean
	), totals AS (
		SELECT p.is_previous, arrivals.volume AS logs_arrived, arrivals.n AS logs_arrived_count, production.sawed, production.sawed_count, production.incomplete, production.produced,
			sales.volume AS sales_volume, sales.amount AS sales_amount
		FROM periods p
		CROSS JOIN LATERAL (
			SELECT COALESCE(SUM(li.volume_m3), 0) AS volume, COALESCE(SUM(li.count), 0) AS n
			FROM log_arrivals la JOIN log_items li ON li.organization_id = la.organization_id AND li.arrival_id = la.id
			WHERE la.organization_id = $1 AND la.arrival_date >= p.start_date AND la.arrival_date <= p.end_date
		) arrivals
		CROSS JOIN LATERAL (
			WITH operations AS (
				SELECT id, produced_boards FROM sawing_operations
				WHERE organization_id = $1 AND date >= p.start_date AND date <= p.end_date
			)
			SELECT COALESCE(SUM(COALESCE(sl.consumed_volume_m3, sl.volume_m3)), 0) AS sawed,
				COALESCE(SUM(sl.consumed_count), 0) AS sawed_count,
				COUNT(*) <> COUNT(sl.consumed_count) AS incomplete,
				CASE WHEN NOT p.is_previous THEN
					(SELECT COALESCE(SUM(b.volume_m3), 0) FROM operations op
					 CROSS JOIN LATERAL jsonb_to_recordset(op.produced_boards) b(volume_m3 numeric))
				END AS produced
			FROM sawed_logs sl JOIN operations so ON sl.sawing_id = so.id
			WHERE sl.organization_id = $1
		) production
		CROSS JOIN LATERAL (
			SELECT COALESCE(SUM(s.total_volume), 0) AS volume, COALESCE(SUM(s.total_price), 0) AS amount
			FROM sales s WHERE s.organization_id = $1
				AND s.created_at >= (p.start_date::timestamp AT TIME ZONE $5::text AT TIME ZONE 'UTC')
				AND s.created_at < ((p.end_date + 1)::timestamp AT TIME ZONE $5::text AT TIME ZONE 'UTC')
		) sales
	), firewood_arrived AS (
		SELECT COALESCE(SUM(volume_m3), 0) AS volume FROM firewood_arrivals
		WHERE organization_id = $1 AND arrival_date >= $2 AND arrival_date <= $3
	), firewood_produced AS (
		SELECT COALESCE(SUM(volume_m3) FILTER (WHERE kind = 'split'), 0) AS split,
			COALESCE(SUM(volume_m3) FILTER (WHERE kind = 'round'), 0) AS round,
			COALESCE(SUM(raw_m3), 0) AS raw
		FROM firewood_processing WHERE organization_id = $1 AND date >= $2 AND date <= $3
	), period_sales AS (
		SELECT s.id FROM sales s WHERE s.organization_id=$1
		AND s.created_at >= ($2::date::timestamp AT TIME ZONE $5::text AT TIME ZONE 'UTC')
		AND s.created_at < (($3::date + 1)::timestamp AT TIME ZONE $5::text AT TIME ZONE 'UTC')
	), period_poles AS (
		SELECT id,log_id,log_count,log_volume_m3,waste_mm FROM pole_operations
		WHERE organization_id=$1 AND created_at >= ($2::date::timestamp AT TIME ZONE $5::text)
		AND created_at < (($3::date+1)::timestamp AT TIME ZONE $5::text)
	)
	SELECT t.logs_arrived, t.logs_arrived_count, t.sawed, t.sawed_count, t.incomplete, t.produced, t.sales_volume, t.sales_amount,
		a.volume, f.split, f.round, f.raw,
		cut.n, cut.volume, cut.waste, sold_logs.n, sold_logs.volume, sold_logs.amount,
		logs.n, logs.volume, sold_poles.n, sold_poles.amount, produced.cut, produced.received,
		(SELECT coalesce(sum(count),0) FROM poles WHERE organization_id=$1),
		COALESCE(prev.logs_arrived, 0), COALESCE(prev.sawed, 0), COALESCE(prev.sales_volume, 0), COALESCE(prev.sales_amount, 0)
	FROM totals t LEFT JOIN totals prev ON prev.is_previous
	CROSS JOIN firewood_arrived a CROSS JOIN firewood_produced f
	CROSS JOIN (SELECT coalesce(sum(log_count),0) n, coalesce(sum(log_volume_m3),0) volume,
		coalesce(sum(waste_mm),0) waste FROM period_poles) cut
	CROSS JOIN (SELECT coalesce(sum(p.initial_count) FILTER (WHERE o.log_id IS NOT NULL),0) cut,
		coalesce(sum(p.initial_count) FILTER (WHERE o.log_id IS NULL),0) received
		FROM poles p JOIN period_poles o ON o.id=p.operation_id WHERE p.organization_id=$1) produced
	CROSS JOIN (SELECT coalesce(sum(remaining_count),0) n, coalesce(sum(remaining_volume_m3),0) volume
		FROM log_items WHERE organization_id=$1) logs
	CROSS JOIN (SELECT coalesce(sum(count),0) n, coalesce(sum(volume_m3),0) volume, coalesce(sum(amount),0) amount
		FROM sale_logs WHERE organization_id=$1 AND sale_id IN (SELECT id FROM period_sales)) sold_logs
	CROSS JOIN (SELECT coalesce(sum(count),0) n, coalesce(sum(amount),0) amount
		FROM sale_poles WHERE organization_id=$1 AND sale_id IN (SELECT id FROM period_sales)) sold_poles
	WHERE NOT t.is_previous`
	err := r.db.QueryRow(ctx, query, orgID, startDate, endDate, withPrevious, domain.BusinessTimeZone()).Scan(
		&stats.TotalLogsArrivedVolume, &stats.TotalLogsArrivedCount, &stats.TotalLogsSawedVolume, &stats.TotalLogsSawedCount, &stats.LogsCountIncomplete,
		&stats.TotalBoardsProducedVolume,
		&stats.TotalSalesVolume, &stats.TotalSalesAmount,
		&stats.FirewoodArrivedVolume, &stats.FirewoodSplitProducedVolume, &stats.FirewoodRoundProducedVolume, &stats.FirewoodRawConsumedVolume,
		&stats.LogsCutCount, &stats.LogsCutVolume, &stats.PoleWasteMM, &stats.LogsSoldCount, &stats.LogsSoldVolume, &stats.LogsSoldAmount,
		&stats.LogsStockCount, &stats.LogsStockVolume, &stats.PolesSoldCount, &stats.PolesSoldAmount, &stats.PolesCutCount, &stats.PolesReceivedCount, &stats.PolesStockCount,
		&previous.TotalLogsArrivedVolume, &previous.TotalLogsSawedVolume, &previous.TotalSalesVolume, &previous.TotalSalesAmount)
	if err != nil {
		return nil, err
	}

	stats.CalculateSawingTotals()
	stock, err := readFirewoodStock(ctx, orgID, r.db)
	if err != nil {
		return nil, err
	}
	stats.FirewoodStock = *stock
	if withPrevious {
		stats.Previous = &previous
	}
	return stats, nil
}

func (r *Repository) GetOrderByID(ctx context.Context, orgID int64, id int64) (*domain.Order, error) {
	orders, err := r.readOrders(ctx, orgID, ` AND o.id = $2`, id)
	if err != nil {
		return nil, err
	}
	if len(orders) == 0 {
		return nil, pgx.ErrNoRows
	}
	return &orders[0], nil
}

func (r *Repository) GetOrderItems(ctx context.Context, orgID int64, orderID int64) ([]domain.OrderItem, error) {
	return orderItems(ctx, r.db, orgID, orderID, true)
}

type orderQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func orderItems(ctx context.Context, db orderQuerier, orgID, orderID int64, grouped bool) ([]domain.OrderItem, error) {
	return readOrderItems(ctx, db, orgID, []int64{orderID}, grouped)
}

func readOrderItems(ctx context.Context, db orderQuerier, orgID int64, ids []int64, grouped bool) ([]domain.OrderItem, error) {
	query := `SELECT id, order_id, COALESCE(board_id, 0), COALESCE(position_number, 0), count, volume_m3, price,
		species, grade, height_mm, width_mm, length_mm, board_type, ROUND(price * volume_m3, 2), packed_count, picks
		FROM order_boards WHERE organization_id = $1 AND order_id = ANY($2) ORDER BY id`
	if grouped {
		query = `SELECT MIN(id), order_id,
			CASE WHEN MIN(COALESCE(board_id, 0)) = MAX(board_id) THEN MIN(board_id) ELSE 0 END,
			CASE WHEN MIN(COALESCE(board_id, 0)) = MAX(board_id) THEN MIN(position_number) ELSE 0 END,
			SUM(count), SUM(volume_m3), price, species, grade, height_mm, width_mm, length_mm, board_type,
			SUM(ROUND(price * volume_m3, 2)), SUM(packed_count), '[]'::jsonb
			FROM order_boards WHERE organization_id = $1 AND order_id = ANY($2)
			GROUP BY order_id, board_type, species, grade, height_mm, width_mm, length_mm, price
			ORDER BY MIN(id)`
	}
	rows, err := db.Query(ctx, query, orgID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]domain.OrderItem, 0)
	for rows.Next() {
		var i domain.OrderItem
		if err := rows.Scan(&i.ID, &i.OrderID, &i.BoardID, &i.PositionNumber, &i.Count, &i.VolumeM3, &i.Price, &i.Species, &i.Grade, &i.HeightMM, &i.WidthMM, &i.LengthMM, &i.BoardType, &i.LineTotal, &i.PackedCount, &i.Picks); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (r *Repository) UpdateOrderStatus(ctx context.Context, orgID int64, id int64, status domain.OrderStatus) error {
	if status != domain.OrderStatusInProgress && status != domain.OrderStatusCanceled {
		return ErrInvalidOrderStatus
	}
	tx, err := r.beginOrgWrite(ctx, orgID)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// AddPayment и CompleteOrder блокируют ту же строку заказа.
	var current domain.OrderStatus
	if err := tx.QueryRow(ctx, `SELECT status FROM orders WHERE organization_id = $1 AND id = $2 FOR UPDATE`, orgID, id).Scan(&current); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrderNotFound
		}
		return err
	}
	if current != domain.OrderStatusNew && current != domain.OrderStatusInProgress {
		return ErrOrderClosed
	}
	if status == domain.OrderStatusCanceled {
		var paid float64
		if err := tx.QueryRow(ctx, `SELECT `+orderPaidExpr+` FROM orders o WHERE o.organization_id = $1 AND o.id = $2`, orgID, id).Scan(&paid); err != nil {
			return err
		}
		if paid > 0 {
			return ErrOrderHasPayments
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE orders SET status = $2, updated_at = NOW() WHERE organization_id = $1 AND id = $3`, orgID, status, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) GetUserByID(ctx context.Context, id int64) (*domain.User, error) {
	query := `SELECT id, COALESCE(login_alias, username), password_hash, role, created_at, COALESCE(display_name, ''), COALESCE(tg_username, ''), password_version FROM users WHERE id = $1`
	var user domain.User
	err := r.db.QueryRow(ctx, query, id).Scan(&user.ID, &user.Username, &user.PasswordHash, &user.Role, &user.CreatedAt, &user.DisplayName, &user.TGUsername, &user.PasswordVersion)
	return &user, err
}

type OrganizationMember struct {
	domain.User
	IsActive bool
}

func (r *Repository) ListOrganizationMembers(ctx context.Context, orgID int64, includeInactive bool) ([]OrganizationMember, error) {
	rows, err := r.db.Query(ctx, `SELECT u.id, COALESCE(u.login_alias, u.username), u.password_hash, om.role, u.created_at,
		COALESCE(u.display_name, ''), COALESCE(u.tg_username, ''), om.is_active
		FROM users u JOIN organization_members om ON om.user_id = u.id
		WHERE om.organization_id = $1 AND ($2 OR om.is_active) ORDER BY u.id`, orgID, includeInactive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := make([]OrganizationMember, 0)
	for rows.Next() {
		var u OrganizationMember
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.CreatedAt, &u.DisplayName, &u.TGUsername, &u.IsActive); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (r *Repository) UpdateUserRole(ctx context.Context, orgID, id int64, role domain.Role, allowManager bool) (bool, error) {
	tx, err := r.beginOrgWrite(ctx, orgID)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, `UPDATE organization_members SET role = $3::role
		WHERE organization_id = $1 AND user_id = $2 AND is_active
		AND ($4 OR role <> 'manager' AND $3::role <> 'manager')`, orgID, id, role, allowManager)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, tx.Commit(ctx)
}

func (r *Repository) DeleteStaffMember(ctx context.Context, orgID, id, actorID int64) error {
	return r.deleteOrganizationMember(ctx, orgID, id, actorID, false)
}

func (r *Repository) DeleteOrganizationMember(ctx context.Context, orgID, id int64) error {
	return r.deleteOrganizationMember(ctx, orgID, id, 0, true)
}

// Права могли измениться после проверки запроса в middleware.
func lockStaffActor(ctx context.Context, tx pgx.Tx, orgID, actorID int64) (bool, error) {
	actor := domain.User{ID: actorID}
	err := tx.QueryRow(ctx, `SELECT COALESCE(login_alias, username) FROM users WHERE id = $1`, actorID).Scan(&actor.Username)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrWebUserProtected
	}
	if err != nil {
		return false, err
	}
	if actor.IsSuperAdmin() {
		return true, nil
	}
	var role domain.Role
	err = tx.QueryRow(ctx, `SELECT role FROM organization_members
		WHERE organization_id = $1 AND user_id = $2 AND is_active FOR SHARE`, orgID, actorID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && role != domain.RoleManager) {
		return false, ErrWebUserProtected
	}
	return false, err
}

// Блокируем пользователя и его роль до завершения операции.
func lockStaffTarget(ctx context.Context, tx pgx.Tx, orgID, id int64, includeInactive, actorIsSuperAdmin bool) (*domain.User, error) {
	u := domain.User{ID: id}
	err := tx.QueryRow(ctx, `SELECT COALESCE(u.login_alias, u.username), u.password_hash, m.role
		FROM users u JOIN organization_members m ON m.user_id = u.id
		WHERE u.id = $1 AND m.organization_id = $2 AND ($3 OR m.is_active)
		FOR UPDATE OF u FOR SHARE OF m`, id, orgID, includeInactive).Scan(&u.Username, &u.PasswordHash, &u.Role)
	if err != nil {
		return nil, err
	}
	if !actorIsSuperAdmin && (u.IsSuperAdmin() || (u.Role != domain.RoleMaster && u.Role != domain.RoleWorker)) {
		return nil, ErrWebUserProtected
	}
	return &u, nil
}

func (r *Repository) deleteOrganizationMember(ctx context.Context, orgID, id, actorID int64, platformAdmin bool) error {
	tx, err := r.beginOrganizationWrite(ctx, orgID, !platformAdmin)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	actorIsSuperAdmin := platformAdmin
	if !platformAdmin {
		if id == actorID {
			return ErrWebUserProtected
		}
		actorIsSuperAdmin, err = lockStaffActor(ctx, tx, orgID, actorID)
		if err != nil {
			return err
		}
	}
	target, err := lockStaffTarget(ctx, tx, orgID, id, platformAdmin, actorIsSuperAdmin)
	if err != nil {
		return err
	}
	if platformAdmin && target.IsSuperAdmin() {
		return ErrWebUserProtected
	}
	tag, err := tx.Exec(ctx, `DELETE FROM organization_members WHERE organization_id = $1 AND user_id = $2
		AND ($3 OR is_active)`, orgID, id, platformAdmin)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	_, err = tx.Exec(ctx, `INSERT INTO deleted_telegram_users (organization_id, username)
		SELECT $1, $2::text WHERE $2::text ~ '^tg_[0-9]+$' ON CONFLICT DO NOTHING`, orgID, target.Username)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

var ErrSharedWebUser = errors.New("сотрудник состоит в нескольких организациях. Пароль общего аккаунта может изменить сам сотрудник или администратор платформы")

func (r *Repository) UpdateUserPassword(ctx context.Context, orgID, id int64, passwordHash string, actorID int64) (bool, error) {
	tx, err := r.beginOrganizationWrite(ctx, orgID, true)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	actorIsSuperAdmin, err := lockStaffActor(ctx, tx, orgID, actorID)
	if err != nil {
		return false, err
	}
	target, err := lockStaffTarget(ctx, tx, orgID, id, false, actorIsSuperAdmin)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if strings.HasPrefix(target.PasswordHash, "tg_") || strings.HasPrefix(strings.ToLower(target.Username), "tg_") {
		return false, nil
	}
	// Отдельный запрос после блокировки users видит членства, добавленные во время ожидания.
	tag, err := tx.Exec(ctx, `UPDATE users SET password_hash = $3, password_version = password_version + 1 WHERE id = $1 AND ($4 OR NOT EXISTS (
		SELECT 1 FROM organization_members WHERE user_id = $1 AND organization_id <> $2
	))`, id, orgID, passwordHash, actorIsSuperAdmin)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, ErrSharedWebUser
	}
	return true, tx.Commit(ctx)
}

// UpdateTelegramProfile сохраняет имя и @username из Telegram (обновляется при каждом входе, чтобы переименования не терялись).
func (r *Repository) UpdateTelegramProfile(ctx context.Context, id int64, displayName, tgUsername string) error {
	_, err := r.db.Exec(ctx, `UPDATE users SET display_name = $2, tg_username = $3 WHERE id = $1`, id, displayName, tgUsername)
	return err
}
