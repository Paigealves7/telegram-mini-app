package repository

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"telegram-mini-app/internal/domain"
)

var ErrInvalidPole = errors.New("проверьте данные столбов")

const poleFields = `p.id, p.operation_id, p.species, p.length_mm, p.diameter_mm, p.initial_count, p.count`

func (r *Repository) GetPoles(ctx context.Context, orgID int64) ([]domain.Pole, error) {
	rows, err := r.db.Query(ctx, `SELECT `+poleFields+` FROM poles p WHERE organization_id=$1 AND count>0
 ORDER BY species,length_mm,diameter_mm,id`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[domain.Pole])
}

func (r *Repository) GetPoleOperations(ctx context.Context, orgID int64, limit, offset int, q string) ([]domain.PoleOperation, error) {
	rows, err := r.db.Query(ctx, `WITH ops AS (
 SELECT * FROM pole_operations o WHERE organization_id=$1 AND ($4='' OR
 concat_ws(' ',o.id,o.log_id,CASE WHEN log_id IS NULL THEN 'Внесение' ELSE 'Нарезка' END) ILIKE '%'||$4||'%'
 OR EXISTS(SELECT FROM poles p WHERE p.organization_id=$1 AND p.operation_id=o.id
 AND concat_ws(' ',p.species,p.length_mm,p.diameter_mm) ILIKE '%'||$4||'%'))
 ORDER BY id DESC LIMIT $2 OFFSET $3)
 SELECT o.id,o.created_by,o.created_at,coalesce(o.log_id,0),o.log_count,o.log_volume_m3,o.waste_mm,`+poleFields+`
 FROM ops o JOIN poles p ON p.organization_id=o.organization_id AND p.operation_id=o.id
 ORDER BY o.id DESC,p.id`, orgID, limit, offset, strings.TrimSpace(q))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ops := []domain.PoleOperation{}
	for rows.Next() {
		var o domain.PoleOperation
		var p domain.Pole
		if err := rows.Scan(&o.ID, &o.CreatedBy, &o.CreatedAt, &o.LogID, &o.LogCount, &o.LogVolumeM3, &o.WasteMM, &p.ID, &p.OperationID, &p.Species, &p.LengthMM, &p.DiameterMM, &p.InitialCount, &p.Count); err != nil {
			return nil, err
		}
		if len(ops) == 0 || ops[len(ops)-1].ID != o.ID {
			ops = append(ops, o)
		}
		last := &ops[len(ops)-1]
		last.Poles = append(last.Poles, p)
	}
	return ops, rows.Err()
}

// Раскладываем от длинных отрезков к коротким. Одинаковые остатки
// взаимозаменяемы. Ограничиваем поиск для сложных смешанных партий.
func cuttingWaste(log domain.LogItem, n int, poles []domain.Pole) (int, error) {
	var pieces []int
	waste := n * log.LengthMM
	for _, p := range poles {
		if !strings.EqualFold(p.Species, log.Species) || p.DiameterMM > log.DiameterMM || p.LengthMM > log.LengthMM {
			return 0, fmt.Errorf("%w: проверьте породу, диаметр и длину относительно сырья", ErrInvalidPole)
		}
		if p.Count > 10000-len(pieces) {
			return 0, fmt.Errorf("%w: разделите нарезку на партии до 10 000 столбов", ErrInvalidPole)
		}
		waste -= p.Count * p.LengthMM
		for range p.Count {
			pieces = append(pieces, p.LengthMM)
		}
	}
	if waste < 0 || len(pieces) < n {
		return 0, fmt.Errorf("%w: проверьте длину и количество брёвен", ErrInvalidPole)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(pieces)))
	if pieces[0] == pieces[len(pieces)-1] {
		if len(pieces) > n*(log.LengthMM/pieces[0]) {
			return 0, fmt.Errorf("%w: столбы не помещаются в выбранные брёвна", ErrInvalidPole)
		}
		return waste, nil
	}
	left := make([]int, n)
	for i := range left {
		left[i] = log.LengthMM
	}
	budget := 2_000_000
	var fit func(int) bool
	fit = func(i int) bool {
		if i == len(pieces) {
			return true
		}
		prev := -1
		for j, mm := range left {
			budget--
			if budget < 0 {
				return false
			}
			if mm < pieces[i] || mm == prev {
				continue
			}
			prev = mm
			left[j] -= pieces[i]
			if fit(i + 1) {
				return true
			}
			left[j] = mm
			if mm == log.LengthMM {
				break
			}
		}
		return false
	}
	if !fit(0) {
		if budget <= 0 {
			return 0, fmt.Errorf("%w: разделите сложную нарезку на несколько операций", ErrInvalidPole)
		}
		return 0, fmt.Errorf("%w: столбы не помещаются в выбранные брёвна", ErrInvalidPole)
	}
	return waste, nil
}

func (r *Repository) CreatePoleOperation(ctx context.Context, orgID int64, op *domain.PoleOperation) error {
	if op.LogID < 0 || op.LogCount < 0 || op.LogCount > 1000 || (op.LogID == 0) != (op.LogCount == 0) || len(op.Poles) == 0 || len(op.Poles) > 100 {
		return ErrInvalidPole
	}
	for i := range op.Poles {
		p := &op.Poles[i]
		p.Species = strings.TrimSpace(p.Species)
		if p.Species == "" || utf8.RuneCountInString(p.Species) > 64 || domain.ValidatePDFText(p.Species) != nil || p.Count <= 0 || p.Count > math.MaxInt32 || p.LengthMM <= 0 || p.LengthMM > math.MaxInt32 || p.DiameterMM < 0 || p.DiameterMM > math.MaxInt32 {
			return ErrInvalidPole
		}
	}
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	op.LogVolumeM3, op.WasteMM = 0, 0
	if op.LogID != 0 {
		var l domain.LogItem
		err = tx.QueryRow(ctx, `SELECT species,length_mm,diameter_mm,remaining_count,remaining_volume_m3
 FROM log_items WHERE organization_id=$1 AND id=$2 FOR UPDATE`, orgID, op.LogID).Scan(&l.Species, &l.LengthMM, &l.DiameterMM, &l.Count, &l.VolumeM3)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLogNotFound
		}
		if err != nil {
			return err
		}
		vol, count, err := consumeLog(l.VolumeM3, l.Count, op.LogCount, 0)
		if err != nil {
			return err
		}
		op.WasteMM, err = cuttingWaste(l, op.LogCount, op.Poles)
		if err != nil {
			return err
		}
		for i := range op.Poles {
			op.Poles[i].Species = l.Species
		}
		op.LogVolumeM3 = domain.M3(domain.Litres(l.VolumeM3) - domain.Litres(vol))
		if _, err = tx.Exec(ctx, `UPDATE log_items SET remaining_count=$3,remaining_volume_m3=$4 WHERE organization_id=$1 AND id=$2`, orgID, op.LogID, count, vol); err != nil {
			return err
		}
	} else if _, _, err = stockAuthor(ctx, tx, orgID, op.CreatedBy, true); err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `INSERT INTO pole_operations(organization_id,created_by,log_id,log_count,log_volume_m3,waste_mm)
 VALUES($1,$2,NULLIF($3::bigint,0),$4,$5,$6) RETURNING id,created_at`, orgID, op.CreatedBy, op.LogID, op.LogCount, op.LogVolumeM3, op.WasteMM).Scan(&op.ID, &op.CreatedAt)
	if err != nil {
		return err
	}
	for i := range op.Poles {
		p := &op.Poles[i]
		p.OperationID, p.InitialCount = op.ID, p.Count
		err = tx.QueryRow(ctx, `INSERT INTO poles(organization_id,operation_id,species,length_mm,diameter_mm,initial_count,count)
 VALUES($1,$2,$3,$4,$5,$6,$6) RETURNING id`, orgID, op.ID, p.Species, p.LengthMM, p.DiameterMM, p.Count).Scan(&p.ID)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *Repository) DeletePoleOperation(ctx context.Context, orgID, id int64) error {
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var logID int64
	var count int
	var vol float64
	if err = tx.QueryRow(ctx, `SELECT coalesce(log_id,0),log_count,log_volume_m3 FROM pole_operations
 WHERE organization_id=$1 AND id=$2 FOR UPDATE`, orgID, id).Scan(&logID, &count, &vol); err != nil {
		return err
	}
	var used bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM poles p WHERE organization_id=$1 AND operation_id=$2
 AND (count<>initial_count OR EXISTS(SELECT FROM pole_adjustments a WHERE a.organization_id=$1 AND a.pole_id=p.id)
 OR EXISTS(SELECT FROM sale_poles s WHERE s.organization_id=$1 AND s.pole_id=p.id)))`, orgID, id).Scan(&used); err != nil {
		return err
	}
	if used {
		return fmt.Errorf("%w: столбы уже проданы или скорректированы", ErrOperationInUse)
	}
	if logID != 0 {
		if _, err = tx.Exec(ctx, `UPDATE log_items SET remaining_count=remaining_count+$3,remaining_volume_m3=remaining_volume_m3+$4
 WHERE organization_id=$1 AND id=$2`, orgID, logID, count, vol); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM pole_operations WHERE organization_id=$1 AND id=$2`, orgID, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) AdjustPole(ctx context.Context, orgID, id, userID int64, count, expectedCount int, reason string) error {
	reason = strings.TrimSpace(reason)
	if count < 0 || count > math.MaxInt32 || expectedCount < 0 || count == expectedCount || reason == "" || utf8.RuneCountInString(reason) > 500 {
		return ErrInvalidPole
	}
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, _, err = adjustmentAuthor(ctx, tx, orgID, userID); err != nil {
		return err
	}
	// Даже после увеличения остатка должно остаться место для полного возврата продаж.
	if count > expectedCount {
		var sold int64
		if err = tx.QueryRow(ctx, `SELECT COALESCE(SUM(count),0) FROM sale_poles
 WHERE organization_id=$1 AND pole_id=$2`, orgID, id).Scan(&sold); err != nil {
			return err
		}
		if int64(count)+sold > math.MaxInt32 {
			return fmt.Errorf("%w: с учётом возможных возвратов количество слишком велико", ErrInvalidPole)
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE poles SET count=$3 WHERE organization_id=$1 AND id=$2 AND count=$4`, orgID, id, count, expectedCount)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrStockChanged
	}
	if _, err = tx.Exec(ctx, `INSERT INTO pole_adjustments(organization_id,pole_id,created_by,old_count,new_count,reason) VALUES($1,$2,$3,$4,$5,$6)`, orgID, id, userID, expectedCount, count, reason); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
