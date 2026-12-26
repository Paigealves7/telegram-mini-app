package repository

import (
	"context"
	"fmt"
	"math"
	"strings"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

type boardSpec struct {
	kind, species, grade  string
	height, width, length int
}

func specOf(i domain.OrderItem) boardSpec {
	return boardSpec{i.BoardType, i.Species, i.Grade, i.HeightMM, i.WidthMM, i.LengthMM}
}

// Для одной цены считаем геометрию всей строки. Другую цену той же
// спецификации и старые ссылки на партии не переставляем относительно FIFO.
func mergeCatalogItems(items []domain.OrderItem) ([]domain.OrderItem, error) {
	out := make([]domain.OrderItem, 0, len(items))
	last := make(map[boardSpec]int)
	for _, i := range items {
		if i.Count <= 0 || i.Count > math.MaxInt32 || i.BoardID < 0 || !domain.ValidMoney(i.Price) {
			return nil, ErrInvalidAmount
		}
		i.LineTotal, i.VolumeM3 = nil, 0
		if i.BoardID != 0 {
			clear(last)
		} else {
			s := specOf(i)
			if (s.kind != domain.BoardTypeEdged && s.kind != domain.BoardTypeUnedged) ||
				strings.TrimSpace(s.species) == "" || s.height <= 0 || s.height > math.MaxInt32 ||
				s.length <= 0 || s.length > math.MaxInt32 || s.width < 0 || s.width > math.MaxInt32 ||
				(s.kind == domain.BoardTypeEdged && s.width == 0) {
				return nil, fmt.Errorf("%w: проверьте вид, породу и размеры доски", ErrInvalidAmount)
			}
			if j, ok := last[s]; ok && out[j].Price == i.Price {
				if i.Count > math.MaxInt32-out[j].Count {
					return nil, fmt.Errorf("%w: слишком много досок одной позиции", ErrInvalidAmount)
				}
				out[j].Count += i.Count
				continue
			}
			last[s] = len(out)
		}
		out = append(out, i)
	}
	return out, nil
}

type boardStock struct {
	byID map[int64]*domain.Board
	fifo map[boardSpec][]*domain.Board
}

func (s boardStock) add(b *domain.Board) {
	s.byID[b.ID] = b
	spec := boardSpec{b.BoardType, b.Species, b.Grade, b.HeightMM, b.WidthMM, b.LengthMM}
	s.fifo[spec] = append(s.fifo[spec], b)
}

// Обе карты указывают на одни и те же остатки. Один запрос блокирует
// и явно указанные партии, и все партии запрошенных групп в порядке id.
func lockBoards(ctx context.Context, tx pgx.Tx, orgID int64, items []domain.OrderItem) (boardStock, error) {
	return loadBoards(ctx, tx, orgID, items, true)
}

func loadBoards(ctx context.Context, tx pgx.Tx, orgID int64, items []domain.OrderItem, lock bool) (boardStock, error) {
	stock := boardStock{make(map[int64]*domain.Board), make(map[boardSpec][]*domain.Board)}
	if len(items) == 0 {
		return stock, nil
	}
	var ids []int64
	specs := make([]domain.OrderItem, 0)
	seen := make(map[boardSpec]bool)
	for _, i := range items {
		if i.BoardID != 0 {
			ids = append(ids, i.BoardID)
		} else if key := specOf(i); !seen[key] {
			// На странице заказов один размер встречается многократно.
			// Не дублируем JOIN и не отправляем замеры партий обратно в БД.
			seen[key] = true
			i.Picks = nil
			specs = append(specs, i)
		}
	}
	// Раздельный поиск позволяет использовать первичный ключ для старых
	// строк и частичный индекс каталога для досок с положительным остатком.
	query := `WITH wanted AS (
			SELECT unnest($2::bigint[]) AS id
			UNION
			SELECT batch.id
			FROM jsonb_to_recordset($3::jsonb) AS spec(board_type text, species text,
				height_mm int, width_mm int, length_mm int, grade text)
			JOIN boards batch USING (board_type, species, height_mm, width_mm, length_mm, grade)
			WHERE batch.organization_id = $1 AND batch.count > 0
		)
		SELECT b.id, b.position_number, b.count, b.volume_m3,
			b.species, b.grade, b.height_mm, b.width_mm, b.length_mm, b.board_type
		FROM boards b JOIN wanted ON wanted.id = b.id
		WHERE b.organization_id = $1 ORDER BY b.id ASC`
	if lock {
		query += " FOR UPDATE OF b"
	}
	rows, err := tx.Query(ctx, query, orgID, ids, specs)
	if err != nil {
		return stock, err
	}
	defer rows.Close()
	for rows.Next() {
		var b domain.Board
		if err := rows.Scan(&b.ID, &b.PositionNumber, &b.Count, &b.VolumeM3, &b.Species, &b.Grade, &b.HeightMM, &b.WidthMM, &b.LengthMM, &b.BoardType); err != nil {
			return stock, err
		}
		stock.add(&b)
	}
	return stock, rows.Err()
}

// Округление выпуска было отдельным для каждой партии. Поэтому возвращать
// при отмене нужно именно снятые со склада литры, даже если покупатель
// оплатил чуть другой объём по геометрии общей строки.
type salePart struct {
	item                domain.OrderItem
	stockVolume, amount float64
}

func takeEdged(b *domain.Board, n int) (float64, error) {
	if n < b.Count {
		original, err := domain.BoardVolume(b.HeightMM, b.WidthMM, b.LengthMM, b.Count)
		if err == nil && original == b.VolumeM3 {
			remaining, err := domain.BoardVolume(b.HeightMM, b.WidthMM, b.LengthMM, b.Count-n)
			if err != nil || remaining >= original {
				return 0, fmt.Errorf("%w: невозможно разделить партию №%d с точностью до литра", ErrStockChanged, b.PositionNumber)
			}
			b.Count, b.VolumeM3 = b.Count-n, remaining
			return domain.M3(domain.Litres(original) - domain.Litres(remaining)), nil
		}
	}
	// Вся партия или остаток после старой пропорциональной продажи.
	return takeBoard(b, n, nil)
}

// allocate расходует только копию остатков в памяти. При закрытии заказа
// входные позиции — исходные строки БД, включая их цены, снимки и объёмы.
func (stock boardStock) allocate(i *domain.OrderItem, closing bool) ([]salePart, error) {
	catalog := i.BoardID == 0
	batches := stock.fifo[specOf(*i)]
	if !catalog {
		b := stock.byID[i.BoardID]
		switch {
		case closing && (b == nil || b.Count < i.Count):
			return nil, ErrStockChanged
		case b == nil:
			return nil, ErrBoardNotFound
		case b.Count == 0:
			return nil, ErrBoardEmpty
		}
		batches = []*domain.Board{b}
	}
	edged := catalog && i.BoardType == domain.BoardTypeEdged
	var parts []salePart
	var litres int64
	var count int
	for _, b := range batches {
		if b.Count == 0 {
			continue
		}
		if count == 0 && !closing {
			i.BoardType, i.Species, i.Grade = b.BoardType, b.Species, b.Grade
			i.HeightMM, i.WidthMM, i.LengthMM = b.HeightMM, b.WidthMM, b.LengthMM
			i.PositionNumber = 0
			if !catalog {
				i.PositionNumber = b.PositionNumber
			}
		}
		n := min(i.Count-count, b.Count)
		var used float64
		var err error
		if edged {
			used, err = takeEdged(b, n)
		} else {
			used, err = takeBoard(b, n, nil)
		}
		if err != nil {
			return nil, err
		}
		count += n
		litres += domain.Litres(used)
		part := *i
		part.BoardID, part.PositionNumber = b.ID, b.PositionNumber
		part.Count = n
		parts = append(parts, salePart{item: part, stockVolume: used})
		if count == i.Count {
			break
		}
	}
	if count != i.Count {
		if closing {
			return nil, fmt.Errorf("%w: не хватает %d шт", ErrStockChanged, i.Count-count)
		}
		return nil, ErrInsufficientStock
	}
	if edged {
		volume, err := domain.BoardVolume(i.HeightMM, i.WidthMM, i.LengthMM, count)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidAmount, err)
		}
		litres = domain.Litres(volume)
	}
	if closing && domain.Litres(i.VolumeM3) != litres {
		return nil, fmt.Errorf("%w: объём позиции изменился с %.3f до %.3f м³", ErrStockChanged, i.VolumeM3, domain.M3(litres))
	}
	if litres < int64(len(parts)) {
		return nil, fmt.Errorf("%w: для каждой партии нужно хотя бы 0,001 м³. Выберите другое количество", ErrStockChanged)
	}
	if litres > domain.MaxLitres || domain.LineCents(i.Price, domain.M3(litres)) > domain.MaxCents {
		return nil, ErrInvalidAmount
	}
	i.VolumeM3 = domain.M3(litres)
	if err := priceParts(parts, edged, litres); err != nil {
		return nil, err
	}
	return parts, nil
}

// Разность нарастающих итогов сохраняет каждый литр и копейку строки.
// Если доска меньше литра, резервируем минимум литр на каждую партию.
func priceParts(parts []salePart, edged bool, totalLitres int64) error {
	var count int
	var litres, cents int64
	for k := range parts {
		p := &parts[k]
		i := &p.item
		count += i.Count
		next := litres + domain.Litres(p.stockVolume)
		if edged {
			volume, err := domain.BoardVolume(i.HeightMM, i.WidthMM, i.LengthMM, count)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidAmount, err)
			}
			remaining := int64(len(parts) - k - 1)
			next = min(max(litres+1, domain.Litres(volume)), totalLitres-remaining)
		}
		nextCents := domain.LineCents(i.Price, domain.M3(next))
		i.VolumeM3, p.amount = domain.M3(next-litres), domain.Rubles(nextCents-cents)
		litres, cents = next, nextCents
	}
	return nil
}

// Ограничение количества строк запроса не касается числа складских партий.
// Все части записываем одним COPY и изменяем каждую затронутую партию один раз.
func recordSaleParts(ctx context.Context, tx pgx.Tx, orgID, saleID int64, parts []salePart) error {
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"sale_boards"}, []string{
		"organization_id", "sale_id", "board_id", "count", "volume_m3", "price",
		"position_number", "species", "grade", "height_mm", "width_mm", "length_mm",
		"board_type", "stock_volume_m3", "line_total",
	}, pgx.CopyFromSlice(len(parts), func(n int) ([]any, error) {
		p := &parts[n]
		i := &p.item
		return []any{orgID, saleID, i.BoardID, i.Count, i.VolumeM3, i.Price,
			i.PositionNumber, i.Species, i.Grade, i.HeightMM, i.WidthMM, i.LengthMM,
			i.BoardType, p.stockVolume, p.amount}, nil
	}))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE boards b SET count = b.count - s.count, volume_m3 = b.volume_m3 - s.volume
		FROM (SELECT board_id, SUM(count) AS count, SUM(stock_volume_m3) AS volume
			FROM sale_boards WHERE organization_id = $1 AND sale_id = $2 GROUP BY board_id) s
		WHERE b.organization_id = $1 AND b.id = s.board_id`, orgID, saleID)
	return err
}
