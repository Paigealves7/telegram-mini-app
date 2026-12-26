package repository

import (
	"context"
	"errors"
	"fmt"
	"math"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

func insertOrderItem(ctx context.Context, tx pgx.Tx, orgID int64, i *domain.OrderItem) error {
	if err := domain.ValidatePDFText(i.Species, i.Grade); err != nil {
		return err
	}
	const query = `INSERT INTO order_boards (organization_id, order_id, board_id, count, volume_m3, price,
		position_number, species, grade, height_mm, width_mm, length_mm, board_type, packed_count, picks)
		VALUES ($1, $2, NULLIF($3::bigint, 0), $4, $5, $6, NULLIF($7::bigint, 0), $8, $9, $10, $11, $12, $13, $14, $15) RETURNING id`
	return tx.QueryRow(ctx, query, orgID, i.OrderID, i.BoardID, i.Count, i.VolumeM3, i.Price,
		i.PositionNumber, i.Species, i.Grade, i.HeightMM, i.WidthMM, i.LengthMM, i.BoardType, i.PackedCount, i.Picks).Scan(&i.ID)
}

func (t *tradeTotals) addPlanned(i domain.OrderItem) error {
	if i.BoardType == domain.BoardTypeUnedged && i.PackedCount == 0 && i.VolumeM3 == 0 && domain.ValidMoney(i.Price) {
		return nil
	}
	return t.add(i.Price, i.VolumeM3)
}

func (s boardStock) available(i domain.OrderItem) int {
	if i.BoardID != 0 {
		if b := s.byID[i.BoardID]; b != nil {
			return b.Count
		}
		return 0
	}
	n := 0
	for _, b := range s.fifo[specOf(i)] {
		n += b.Count
	}
	return n
}

func setBoardSpec(i *domain.OrderItem, b *domain.Board) {
	i.BoardType, i.Species, i.Grade = b.BoardType, b.Species, b.Grade
	i.HeightMM, i.WidthMM, i.LengthMM = b.HeightMM, b.WidthMM, b.LengthMM
}

func setPlannedVolume(i *domain.OrderItem) error {
	v, err := domain.BoardVolume(i.HeightMM, i.WidthMM, i.LengthMM, i.Count)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidAmount, err)
	}
	i.VolumeM3 = v
	return nil
}

// При создании включаем имеющиеся доски, оставляя в count весь заказ.
// Входные замеры, готовность и номера складских позиций не принимаем.
func (s boardStock) plan(i *domain.OrderItem) error {
	i.Picks = []domain.BoardPick{}
	i.PositionNumber = 0
	if i.BoardID != 0 {
		b := s.byID[i.BoardID]
		if b == nil {
			return ErrBoardNotFound
		}
		setBoardSpec(i, b)
		i.PositionNumber = b.PositionNumber
	}
	i.PackedCount = min(i.Count, s.available(*i))
	i.ReadyCount = i.PackedCount
	if i.PackedCount != 0 {
		part := *i
		part.Count = i.PackedCount
		parts, err := s.allocate(&part, false)
		if err != nil {
			return err
		}
		i.VolumeM3 = part.VolumeM3
		if i.BoardType == domain.BoardTypeUnedged {
			for _, p := range parts {
				i.Picks = append(i.Picks, domain.BoardPick{BoardID: p.item.BoardID, Count: p.item.Count, VolumeM3: p.stockVolume})
			}
		}
	}
	if i.BoardType == domain.BoardTypeEdged && i.PackedCount < i.Count {
		return setPlannedVolume(i)
	}
	return nil
}

func packingShortage(i domain.OrderItem) error {
	dim := fmt.Sprintf("%d×%d×%d мм", i.WidthMM, i.HeightMM, i.LengthMM)
	kind := "обрезная"
	if i.BoardType == domain.BoardTypeUnedged {
		kind = "необрезная"
		if i.WidthMM == 0 {
			dim = fmt.Sprintf("%d×%d мм", i.HeightMM, i.LengthMM)
		}
	}
	return fmt.Errorf("%w: %s %s, %s, сорт %s — не хватает %d шт. Проверьте комплектацию и замеры",
		ErrStockChanged, i.Species, kind, dim, i.Grade, i.Count-i.ReadyCount)
}

// Один алгоритм для списка и списания. Внутри заказа каждую штуку можно
// использовать один раз. До продажи меняется только копия склада в памяти.
func (s boardStock) checkPacking(i *domain.OrderItem, measure bool) ([]salePart, error) {
	i.ReadyCount = 0
	if i.PackedCount == 0 {
		return nil, nil
	}
	if i.BoardType == domain.BoardTypeUnedged && len(i.Picks) > 0 {
		return s.takePicks(i, measure)
	}

	// Обрезные и старые заказы без замеров партий идут по прежним правилам.
	part := *i
	part.Count = min(i.PackedCount, s.available(*i))
	if part.Count == 0 {
		return nil, nil
	}
	parts, err := s.allocate(&part, part.Count == i.Count)
	if err != nil {
		return nil, err
	}
	i.ReadyCount = part.Count
	return parts, nil
}

// При ручной комплектации замер берём заново из партии. При последующем
// чтении и отгрузке нельзя подменить выбранную партию или согласованный объём.
func (s boardStock) takePicks(i *domain.OrderItem, measure bool) ([]salePart, error) {
	var litres int64
	parts := make([]salePart, 0, len(i.Picks))
	for k := range i.Picks {
		p := &i.Picks[k]
		b := s.byID[p.BoardID]
		if b == nil || b.Count == 0 || p.Count <= 0 {
			continue
		}
		part := *i
		setBoardSpec(&part, b)
		if specOf(part) != specOf(*i) {
			continue
		}
		part.Count = min(p.Count, b.Count)
		part.BoardID, part.PositionNumber = b.ID, b.PositionNumber
		var expected *float64
		if !measure && part.Count == p.Count {
			expected = &p.VolumeM3
		}
		volume, err := takeBoard(b, part.Count, expected)
		if err != nil {
			continue
		}
		if measure {
			p.VolumeM3 = volume
		}
		i.ReadyCount += part.Count
		litres += domain.Litres(volume)
		parts = append(parts, salePart{item: part, stockVolume: volume})
	}
	if measure {
		i.VolumeM3 = domain.M3(litres)
	}
	if i.ReadyCount != i.PackedCount {
		return nil, nil
	}
	if domain.Litres(i.VolumeM3) != litres {
		i.ReadyCount = 0
		return nil, ErrStockChanged
	}
	if litres > domain.MaxLitres || domain.LineCents(i.Price, i.VolumeM3) > domain.MaxCents {
		return nil, ErrInvalidAmount
	}
	return parts, priceParts(parts, false, litres)
}

// Единица готовности — одно изделие или бревно либо одна строка дров (без смешивания
// штук и кубометров). Неполный заказ не округляем до 100%.
func updateReadiness(o *domain.Order, wood *domain.FirewoodStock) {
	o.Readiness, o.MissingCount, o.MissingPositions = 0, 0, 0
	var total, ready int
	add := func(count, prepared int) {
		total += count
		ready += prepared
		if prepared < count {
			o.MissingCount += count - prepared
			o.MissingPositions++
		}
	}
	for _, i := range o.LogItems {
		add(i.Count, i.ReadyCount)
	}
	for _, i := range o.PoleItems {
		add(i.Count, i.ReadyCount)
	}
	for _, i := range o.Items {
		add(i.Count, i.ReadyCount)
	}
	remaining := map[string]int64{}
	if wood != nil {
		remaining["split"], remaining["round"] = domain.Litres(wood.SplitM3), domain.Litres(wood.RoundM3)
	}
	for _, f := range o.FirewoodItems {
		total++
		remaining[f.Kind] -= domain.Litres(f.VolumeM3)
		if wood == nil || remaining[f.Kind] >= 0 {
			ready++
		} else {
			o.MissingPositions++
		}
	}
	if total > 0 {
		o.Readiness = 100 * ready / total
	}
}

// Копируем только нужные партии. Заказы не конкурируют за остаток до отгрузки.
func (s boardStock) forOrder(items []domain.OrderItem) boardStock {
	out := boardStock{make(map[int64]*domain.Board), make(map[boardSpec][]*domain.Board)}
	for _, i := range items {
		key := specOf(i)
		if _, ok := out.fifo[key]; ok {
			continue
		}
		for _, b := range s.fifo[key] {
			copy := *b
			out.add(&copy)
		}
	}
	// После пересортировки старые строки по board_id по-прежнему ссылаются
	// на исходную партию. Не дублируем её, если она уже попала в FIFO.
	for _, i := range items {
		if b := s.byID[i.BoardID]; b != nil && out.byID[b.ID] == nil {
			copy := *b
			out.byID[b.ID] = &copy
		}
	}
	return out
}

// Число запросов на страницу не зависит от количества заказов.
func loadPacking(ctx context.Context, tx pgx.Tx, orgID int64, orders []domain.Order) error {
	if len(orders) == 0 {
		return nil
	}
	ids := make([]int64, len(orders))
	byID := make(map[int64]*domain.Order, len(orders))
	for j := range orders {
		ids[j] = orders[j].ID
		byID[ids[j]] = &orders[j]
	}
	if err := loadTimber(ctx, tx, orgID, ids, byID); err != nil {
		return err
	}
	items, err := readOrderItems(ctx, tx, orgID, ids, false)
	if err != nil {
		return err
	}
	var wanted []domain.OrderItem
	for _, i := range items {
		o := byID[i.OrderID]
		o.Items = append(o.Items, i)
		if o.Status != domain.OrderStatusCompleted && o.Status != domain.OrderStatusCanceled {
			wanted = append(wanted, i)
		}
	}
	rows, err := tx.Query(ctx, `SELECT order_id,kind,volume_m3,price FROM order_firewood
		WHERE organization_id = $1 AND order_id = ANY($2) ORDER BY id`, orgID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	hasWood := false
	for rows.Next() {
		var id int64
		var f domain.FirewoodOrderItem
		if err := rows.Scan(&id, &f.Kind, &f.VolumeM3, &f.Price); err != nil {
			return err
		}
		o := byID[id]
		o.FirewoodItems = append(o.FirewoodItems, f)
		hasWood = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var wood *domain.FirewoodStock
	if hasWood {
		wood, err = readFirewoodStock(ctx, orgID, tx)
		if err != nil {
			return err
		}
	}
	stock, err := loadBoards(ctx, tx, orgID, wanted, false)
	if err != nil {
		return err
	}
	for j := range orders {
		o := &orders[j]
		switch o.Status {
		case domain.OrderStatusCompleted:
			o.Readiness = 100
			for k := range o.Items {
				o.Items[k].ReadyCount = o.Items[k].Count
			}
		case domain.OrderStatusCanceled:
			continue
		default:
			copy := stock.forOrder(o.Items)
			for k := range o.Items {
				// Расхождение с замером или невозможность списания до литра
				// отражается в ReadyCount, не ломая список других заказов.
				_, _ = copy.checkPacking(&o.Items[k], false)
			}
			updateReadiness(o, wood)
		}
	}
	return nil
}

// PackOrder меняет комплектацию строки досок или столбов либо добавляет товар.
func (r *Repository) PackOrder(ctx context.Context, orgID, orderID int64, req domain.OrderPacking) (*domain.Order, error) {
	board := req.ItemID != 0 || len(req.Picks) > 0
	choices := 0
	for _, chosen := range []bool{board, req.LogItem != nil, req.PoleItem != nil, req.PoleItemID != 0, req.FirewoodItem != nil} {
		if chosen {
			choices++
		}
	}
	if choices != 1 || req.ItemID < 0 || !domain.ValidMoney(req.Price) || req.PoleItemID < 0 || req.PackedCount < 0 || (req.PoleItemID == 0 && req.PackedCount != 0) {
		return nil, ErrInvalidAmount
	}
	for _, p := range req.Picks {
		if p.BoardID <= 0 || p.Count <= 0 || p.Count > math.MaxInt32 {
			return nil, ErrInvalidAmount
		}
	}
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var o domain.Order
	err = scanOrder(tx.QueryRow(ctx, orderSelect+` WHERE o.organization_id = $1 AND o.id = $2 FOR UPDATE`, orgID, orderID), &o)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	if o.Status == domain.OrderStatusCompleted || o.Status == domain.OrderStatusCanceled {
		return nil, ErrOrderClosed
	}
	if !req.ExpectedUpdatedAt.IsZero() && !req.ExpectedUpdatedAt.Equal(o.UpdatedAt) {
		return nil, fmt.Errorf("%w: заказ уже изменён, обновите его перед комплектацией", ErrStockChanged)
	}
	if board {
		err = packBoards(ctx, tx, orgID, orderID, req)
	} else {
		err = packGoods(ctx, tx, orgID, orderID, req)
	}
	if err != nil {
		return nil, err
	}
	// После изменения перечитываем все виды товаров и оплаты в той же транзакции.
	err = tx.QueryRow(ctx, `UPDATE orders o SET updated_at = clock_timestamp()
		WHERE organization_id = $1 AND id = $2 RETURNING updated_at, `+orderPaidExpr, orgID, orderID).Scan(&o.UpdatedAt, &o.PaidAmount)
	if err != nil {
		return nil, err
	}
	orders := []domain.Order{o}
	if err := loadPacking(ctx, tx, orgID, orders); err != nil {
		return nil, err
	}
	o = orders[0]
	totals, err := newTradeTotals(o.DeliveryPrice, o.ExtraPrice, o.FirewoodItems)
	if err != nil {
		return nil, err
	}
	for _, item := range o.Items {
		if err := totals.addPlanned(item); err != nil {
			return nil, err
		}
	}
	for _, item := range o.LogItems {
		if err := totals.add(item.Price, item.VolumeM3); err != nil {
			return nil, err
		}
	}
	for k := range o.PoleItems {
		if err := totals.addPole(&o.PoleItems[k]); err != nil {
			return nil, err
		}
	}
	o.TotalPrice = domain.Rubles(totals.cents)
	return &o, tx.Commit(ctx)
}

func packGoods(ctx context.Context, tx pgx.Tx, orgID, orderID int64, req domain.OrderPacking) error {
	if f := req.FirewoodItem; f != nil {
		if f.Kind != "split" && f.Kind != "round" {
			return ErrInvalidAmount
		}
		if err := lockFirewood(ctx, tx, orgID); err != nil {
			return err
		}
		items, err := firewoodOrderItems(ctx, tx, orgID, orderID)
		if err != nil {
			return err
		}
		if len(items) >= 100 {
			return ErrInvalidAmount
		}
		items = append(items, *f)
		if _, err := newTradeTotals(0, 0, items); err != nil {
			return err
		}
		if err := checkFirewoodOrderStock(ctx, tx, orgID, items); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO order_firewood(organization_id,order_id,kind,volume_m3,price) VALUES($1,$2,$3,$4,$5)`, orgID, orderID, f.Kind, f.VolumeM3, f.Price)
		return err
	}
	o := domain.Order{ID: orderID}
	if err := loadTimber(ctx, tx, orgID, []int64{orderID}, map[int64]*domain.Order{orderID: &o}); err != nil {
		return err
	}
	if req.PoleItemID != 0 {
		for _, i := range o.PoleItems {
			if i.ID != req.PoleItemID {
				continue
			}
			n, err := poleAvailable(ctx, tx, orgID, orderID, i)
			if err != nil {
				return err
			}
			if req.PackedCount > min(n, i.Count) {
				return fmt.Errorf("%w: можно собрать %d шт.", ErrStockChanged, min(n, i.Count))
			}
			_, err = tx.Exec(ctx, `UPDATE order_poles SET packed_count=$4 WHERE organization_id=$1 AND order_id=$2 AND id=$3`, orgID, orderID, i.ID, req.PackedCount)
			return err
		}
		return ErrOrderNotFound
	}
	added := domain.Order{ID: orderID}
	if change := req.LogItem; change != nil {
		var found, duplicate bool
		for _, i := range o.LogItems {
			if i.ID == change.ID {
				found = true
				continue
			}
			if i.LogID == change.LogID {
				duplicate = true
			}
		}
		if change.ID != 0 && !found {
			return ErrOrderNotFound
		}
		if duplicate {
			return fmt.Errorf("%w: позиция брёвен уже добавлена", ErrInvalidAmount)
		}
		added.LogItems = []domain.LogTradeItem{*change}
		if change.ID != 0 {
			if err := priceLogs(ctx, tx, orgID, added.LogItems, false, &tradeTotals{}); err != nil {
				return err
			}
			i := added.LogItems[0]
			_, err := tx.Exec(ctx, `UPDATE order_logs SET log_id=$4,position_number=$5,batch_number=$6,species=$7,
      length_mm=$8,diameter_mm=$9,count=$10,volume_m3=$11,price=$12,amount=$13
     WHERE organization_id=$1 AND order_id=$2 AND id=$3`, orgID, orderID, i.ID, i.LogID, i.PositionNumber, i.BatchNumber, i.Species,
				i.LengthMM, i.DiameterMM, i.Count, i.VolumeM3, i.Price, i.Amount)
			return err
		}
		if len(o.LogItems) >= 100 {
			return ErrInvalidAmount
		}
	} else {
		if len(o.PoleItems) >= 100 {
			return ErrInvalidAmount
		}
		added.PoleItems = []domain.PoleTradeItem{*req.PoleItem}
	}
	return planTimber(ctx, tx, orgID, &added, &tradeTotals{})
}

func packBoards(ctx context.Context, tx pgx.Tx, orgID, orderID int64, req domain.OrderPacking) error {
	var o domain.Order
	var err error
	o.Items, err = orderItems(ctx, tx, orgID, orderID, false)
	if err != nil {
		return err
	}
	idx := len(o.Items)
	if req.ItemID == 0 {
		if idx >= 100 {
			return fmt.Errorf("%w: в заказе может быть не более 100 позиций досок", ErrInvalidAmount)
		}
		// В блокировку FIFO включаем все партии этого размера. После получения
		// блокировок repack повторно сверяет каждую партию со спецификацией.
		item := domain.OrderItem{OrderID: orderID, Price: req.Price}
		err := tx.QueryRow(ctx, `SELECT board_type, species, grade, height_mm, width_mm, length_mm
			FROM boards WHERE organization_id = $1 AND id = $2`, orgID, req.Picks[0].BoardID).
			Scan(&item.BoardType, &item.Species, &item.Grade, &item.HeightMM, &item.WidthMM, &item.LengthMM)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBoardNotFound
		}
		if err != nil {
			return err
		}
		o.Items = append(o.Items, item)
	} else {
		for k := range o.Items {
			if o.Items[k].ID == req.ItemID {
				idx = k
				break
			}
		}
		if idx == len(o.Items) {
			return ErrOrderNotFound
		}
	}

	wanted := append([]domain.OrderItem(nil), o.Items...)
	// Для старой строки после редактирования разрешены другие партии того же размера.
	if wanted[idx].BoardID != 0 {
		spec := wanted[idx]
		spec.BoardID = 0
		wanted = append(wanted, spec)
	}
	for _, p := range req.Picks {
		wanted = append(wanted, domain.OrderItem{BoardID: p.BoardID})
	}
	stock, err := lockBoards(ctx, tx, orgID, wanted)
	if err != nil {
		return err
	}
	i := &o.Items[idx]
	if err := stock.repack(o.Items, idx, req.Picks); err != nil {
		return err
	}
	if req.ItemID == 0 {
		err = insertOrderItem(ctx, tx, orgID, i)
	} else {
		_, err = tx.Exec(ctx, `UPDATE order_boards SET board_id = NULL, position_number = NULL,
			packed_count = $4, picks = $5, volume_m3 = $6
			WHERE organization_id = $1 AND order_id = $2 AND id = $3`, orgID, orderID, i.ID, i.PackedCount, i.Picks, i.VolumeM3)
	}
	if err != nil {
		return err
	}
	return nil
}

func (s boardStock) repack(items []domain.OrderItem, idx int, picks []domain.BoardPick) error {
	// Запрещаем дважды учитывать одни и те же доски в разных строках заказа.
	before := s.forOrder(items)
	for j := range items {
		_, _ = before.checkPacking(&items[j], false)
	}

	i := &items[idx]
	i.PackedCount, i.BoardID, i.PositionNumber, i.VolumeM3 = 0, 0, 0, 0
	i.Picks = []domain.BoardPick{}
	seen := map[int64]bool{}
	for _, p := range picks {
		b := s.byID[p.BoardID]
		if b == nil {
			return ErrBoardNotFound
		}
		if b.Count <= 0 {
			return ErrBoardEmpty
		}
		if specOf(*i) != (boardSpec{b.BoardType, b.Species, b.Grade, b.HeightMM, b.WidthMM, b.LengthMM}) {
			return fmt.Errorf("%w: партия №%d не соответствует позиции заказа", ErrInvalidAmount, b.PositionNumber)
		}
		if seen[p.BoardID] || i.PackedCount > math.MaxInt32-p.Count {
			return fmt.Errorf("%w: проверьте количество и повторы партий", ErrInvalidAmount)
		}
		seen[p.BoardID] = true
		i.PackedCount += p.Count
		if i.BoardType == domain.BoardTypeUnedged {
			i.Picks = append(i.Picks, domain.BoardPick{BoardID: b.ID, Count: p.Count})
		}
	}
	if i.ID == 0 {
		i.Count = i.PackedCount
	}
	if i.PackedCount > i.Count {
		return fmt.Errorf("%w: собрано больше, чем заказано", ErrInvalidAmount)
	}
	if i.BoardType == domain.BoardTypeEdged {
		if err := setPlannedVolume(i); err != nil {
			return err
		}
	}
	for k := range items {
		item := &items[k]
		previous := item.ReadyCount
		_, err := s.checkPacking(item, k == idx)
		if k == idx {
			if err != nil {
				return err
			}
			if item.ReadyCount < item.PackedCount {
				return fmt.Errorf("%w: из выбранных %d шт доступно %d шт", ErrStockChanged, item.PackedCount, item.ReadyCount)
			}
		} else if item.ReadyCount < previous {
			return fmt.Errorf("%w: эти доски уже учтены в другой строке заказа", ErrStockChanged)
		}
	}
	amount := domain.Rubles(domain.LineCents(i.Price, i.VolumeM3))
	i.LineTotal = &amount
	return nil
}
