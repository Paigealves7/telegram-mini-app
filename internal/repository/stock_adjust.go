package repository

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

var ErrLogSurplus = errors.New("излишек можно добавить только для пиломатериалов")

func lenLabel(mm int) string {
	return strings.Replace(strconv.FormatFloat(float64(mm)/1000, 'f', -1, 64), ".", ",", 1) + " м"
}

// Роль берём из текущей лесопилки и фиксируем вместе с именем на момент операции.
func adjustmentAuthor(ctx context.Context, tx pgx.Tx, orgID, userID int64) (name, role string, err error) {
	return stockAuthor(ctx, tx, orgID, userID, false)
}

func stockAuthor(ctx context.Context, tx pgx.Tx, orgID, userID int64, allowMaster bool) (name, role string, err error) {
	var u domain.User
	err = tx.QueryRow(ctx, `SELECT u.id, u.username,
		COALESCE(NULLIF(btrim(u.display_name), ''), '@' || NULLIF(btrim(u.tg_username, '@ '), ''), u.username),
		COALESCE((SELECT m.role::text FROM organization_members m
			WHERE m.user_id = u.id AND m.organization_id = $1 AND m.is_active FOR SHARE), '')
		FROM users u WHERE u.id = $2 FOR SHARE`, orgID, userID).Scan(&u.ID, &u.Username, &name, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrOrganizationMembershipNotFound
	}
	if err != nil {
		return "", "", err
	}
	if u.IsSuperAdmin() {
		return name, "super_admin", nil
	}
	if role != string(domain.RoleManager) && !(allowMaster && role == string(domain.RoleMaster)) {
		return "", "", ErrOrganizationMembershipNotFound
	}
	return name, role, nil
}

func boardForAdjustment(ctx context.Context, tx pgx.Tx, orgID, id int64) (domain.Board, error) {
	var b domain.Board
	err := tx.QueryRow(ctx, `SELECT position_number, height_mm, width_mm, length_mm, species, grade, count, volume_m3, price_per_m3, board_type
		FROM boards b WHERE organization_id = $1 AND id = $2
			AND NOT EXISTS (SELECT 1 FROM board_receipts r WHERE r.organization_id = $1
				AND r.id = b.receipt_id AND r.cancelled_at IS NOT NULL)
		FOR UPDATE`, orgID, id).
		Scan(&b.PositionNumber, &b.HeightMM, &b.WidthMM, &b.LengthMM, &b.Species, &b.Grade, &b.Count, &b.VolumeM3, &b.PricePerM3, &b.BoardType)
	return b, err
}

func boardLabel(b domain.Board) string {
	name := "Доска"
	if b.BoardType == domain.BoardTypeUnedged {
		name = "Необрезная доска"
	}
	dimensions := strconv.Itoa(b.HeightMM)
	if b.WidthMM > 0 {
		dimensions = strconv.Itoa(b.WidthMM) + "×" + dimensions
	}
	label := fmt.Sprintf("%s №%d · %s · %s мм · %s", name, b.PositionNumber, b.Species, dimensions, lenLabel(b.LengthMM))
	if b.Grade != "" {
		label += " · сорт " + b.Grade
	}
	return label
}

// В сохранённых снимках журнала порядок размеров — толщина × ширина.
// Меняем порядок при записи и чтении, чтобы старые снимки показывались корректно.
var (
	boardLabelDimensions = regexp.MustCompile(`^((?:Доска|Необрезная доска) №[0-9]+ · .* · )([0-9]+)×([0-9]+)( мм · [0-9]+(?:,[0-9]+)? м(?: · сорт .*?)?(?: · цена за м³ .*)?)$`)
	boardLabelChange     = regexp.MustCompile(` → (?:Доска|Необрезная доска) №[0-9]+ · `)
)

func reverseBoardLabelDimensions(label string) string {
	const replacement = `${1}${3}×${2}${4}`
	// При изменении характеристик в снимке есть две отдельные метки доски.
	if change := boardLabelChange.FindStringIndex(label); change != nil {
		return boardLabelDimensions.ReplaceAllString(label[:change[0]], replacement) + " → " +
			boardLabelDimensions.ReplaceAllString(label[change[0]+len(" → "):], replacement)
	}
	return boardLabelDimensions.ReplaceAllString(label, replacement)
}

func saveStockAdjustment(ctx context.Context, tx pgx.Tx, orgID int64, a *domain.StockAdjustment) error {
	name, role, err := adjustmentAuthor(ctx, tx, orgID, a.CreatedBy)
	if err != nil {
		return err
	}
	a.UserName, a.UserRole = name, role
	a.DeltaCount = *a.AfterCount - *a.BeforeCount
	a.DeltaVolume = domain.M3(domain.Litres(*a.AfterVolume) - domain.Litres(*a.BeforeVolume))
	storedLabel := a.ItemLabel
	if a.Kind == "board" {
		storedLabel = reverseBoardLabelDimensions(storedLabel)
	}
	return tx.QueryRow(ctx, `INSERT INTO stock_adjustments
		(organization_id, kind, item_id, item_label, delta_count, delta_volume, reason, note,
		 created_by, author_name, author_role, before_count, before_volume)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id, created_at`,
		orgID, a.Kind, a.ItemID, storedLabel, a.DeltaCount, a.DeltaVolume, a.Reason, a.Note,
		a.CreatedBy, name, role, a.BeforeCount, a.BeforeVolume).Scan(&a.ID, &a.CreatedAt)
}

// AdjustStock списывает (брак, потеря, свои нужды, другое) или добавляет (излишек) count штук позиции склада
// и записывает операцию в журнал. Излишек необрезной доски требует фактического замера.
func (r *Repository) AdjustStock(ctx context.Context, orgID int64, kind string, itemID int64, count int, reason, note string, userID int64, measuredVolume ...float64) (*domain.StockAdjustment, error) {
	if count <= 0 || count > 1000000 || (reason == "other" && strings.TrimSpace(note) == "") {
		return nil, errors.New("проверьте количество и причину корректировки")
	}
	sign := -1
	if reason == "surplus" {
		sign = 1
	}
	if kind == "log" && sign > 0 {
		return nil, ErrLogSurplus
	}

	tx, err := r.beginOrgWrite(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	adj := domain.StockAdjustment{Kind: kind, ItemID: itemID, Reason: reason, Note: note, CreatedBy: userID}

	switch kind {
	case "board":
		b, err := boardForAdjustment(ctx, tx, orgID, itemID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrBoardNotFound
			}
			return nil, err
		}
		cnt, vol := b.Count, b.VolumeM3
		newCount := int64(cnt) + int64(sign)*int64(count)
		if newCount < 0 {
			return nil, ErrInsufficientStock
		}
		if newCount > math.MaxInt32 {
			return nil, ErrStockChanged
		}
		newCnt := int(newCount)
		var newVol float64
		switch {
		case b.BoardType == domain.BoardTypeEdged:
			if newCnt > 0 {
				newVol, err = domain.BoardVolume(b.HeightMM, b.WidthMM, b.LengthMM, newCnt)
				if err != nil {
					return nil, fmt.Errorf("%w: %v", ErrInvalidAmount, err)
				}
			}
		case sign < 0:
			dv := domain.ItemVolume(cnt, vol, count)
			if dv <= 0 {
				return nil, ErrStockChanged
			}
			newVol = domain.M3(domain.Litres(vol) - domain.Litres(dv))
		default:
			surplus := b
			surplus.Count, surplus.VolumeM3 = count, 0
			if len(measuredVolume) > 0 {
				surplus.VolumeM3 = measuredVolume[0]
			}
			if err := surplus.NormalizeVolume(); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidAmount, err)
			}
			litres := domain.Litres(vol) + domain.Litres(surplus.VolumeM3)
			if litres > domain.MaxLitres {
				return nil, ErrStockChanged
			}
			newVol = domain.M3(litres)
		}
		if _, err := tx.Exec(ctx, `UPDATE boards SET count = $2, volume_m3 = $3 WHERE organization_id = $1 AND id = $4`, orgID, newCnt, newVol, itemID); err != nil {
			return nil, err
		}
		adj.BeforeCount, adj.BeforeVolume, adj.AfterCount, adj.AfterVolume = &cnt, &vol, &newCnt, &newVol
		adj.ItemLabel = boardLabel(b)

	case "log":
		var l, d, rc int
		var batch, position int64
		var species string
		var rv float64
		err := tx.QueryRow(ctx, `SELECT i.length_mm, i.diameter_mm, i.species, a.batch_number, i.position_number,
			i.remaining_count, i.remaining_volume_m3 FROM log_items i
			JOIN log_arrivals a ON a.organization_id = i.organization_id AND a.id = i.arrival_id
			WHERE i.organization_id = $1 AND i.id = $2 FOR UPDATE OF i`, orgID, itemID).
			Scan(&l, &d, &species, &batch, &position, &rc, &rv)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrLogNotFound
			}
			return nil, err
		}
		newVol, newCnt, err := consumeLog(rv, rc, count, 0)
		if err != nil {
			return nil, ErrInsufficientStock
		}
		if _, err := tx.Exec(ctx, `UPDATE log_items SET remaining_count = $2, remaining_volume_m3 = $3 WHERE organization_id = $1 AND id = $4`, orgID, newCnt, newVol, itemID); err != nil {
			return nil, err
		}
		adj.BeforeCount, adj.BeforeVolume, adj.AfterCount, adj.AfterVolume = &rc, &rv, &newCnt, &newVol
		adj.ItemLabel = fmt.Sprintf("Бревно №%d · %s · Ø%d мм · %s · партия №%d", position, species, d, lenLabel(l), batch)

	default:
		return nil, errors.New("неизвестный вид позиции")
	}

	if err := saveStockAdjustment(ctx, tx, orgID, &adj); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &adj, nil
}

func (r *Repository) ListStockAdjustments(ctx context.Context, orgID int64, limit, offset int) ([]domain.StockAdjustment, error) {
	rows, err := r.db.Query(ctx, `
		WITH history AS (
		SELECT id, kind, item_id, item_label, delta_count, delta_volume, reason, note,
		       COALESCE(created_by, 0) AS created_by, author_name, author_role, created_at,
		       before_count, before_count + delta_count, before_volume, before_volume + delta_volume
		FROM stock_adjustments WHERE organization_id = $1
		UNION ALL
		SELECT f.id, v.kind, 0, v.label, 0, v.delta, f.reason, '',
		       COALESCE(f.created_by, 0), f.author_name, f.author_role, f.created_at,
		       NULL, NULL, v.initial, v.initial + v.delta
		FROM firewood_stock_adjustments f
		CROSS JOIN LATERAL (VALUES
			('firewood_raw', 'Дрова · сырьё', f.raw_before_m3, f.raw_delta_m3),
			('firewood_split', 'Дрова · колотые', f.split_before_m3, f.split_delta_m3),
			('firewood_round', 'Дрова · чурбаки', f.round_before_m3, f.round_delta_m3)
		) v(kind, label, initial, delta)
		WHERE f.organization_id = $1 AND v.delta <> 0
		ORDER BY created_at DESC, id DESC, kind LIMIT $2 OFFSET $3
		)
		SELECT h.*, COALESCE(u.username, ''), COALESCE(NULLIF(btrim(u.display_name), ''),
			'@' || NULLIF(btrim(u.tg_username, '@ '), ''), u.username, '')
		FROM history h LEFT JOIN users u ON h.author_name = '' AND u.id = h.created_by
		ORDER BY h.created_at DESC, h.id DESC, h.kind`, orgID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.StockAdjustment, 0)
	for rows.Next() {
		var a domain.StockAdjustment
		var legacy domain.User
		if err := rows.Scan(&a.ID, &a.Kind, &a.ItemID, &a.ItemLabel, &a.DeltaCount, &a.DeltaVolume, &a.Reason, &a.Note,
			&a.CreatedBy, &a.UserName, &a.UserRole, &a.CreatedAt, &a.BeforeCount, &a.AfterCount, &a.BeforeVolume, &a.AfterVolume,
			&legacy.Username, &legacy.DisplayName); err != nil {
			return nil, err
		}
		// До миграции супер-админ мог править склад без записи в organization_members.
		legacy.ID = a.CreatedBy
		if a.UserName == "" && legacy.Username != "" && legacy.IsSuperAdmin() {
			a.UserName, a.UserRole = legacy.DisplayName, "super_admin"
		}
		if a.Kind == "board" {
			a.ItemLabel = reverseBoardLabelDimensions(a.ItemLabel)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
