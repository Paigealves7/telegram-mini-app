package repository

import (
	"context"
	"errors"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

var (
	ErrBoardReceiptUsed     = errors.New("нельзя отменить поступление: доски уже проданы, добавлены в заказ или изменены на складе")
	ErrBoardReceiptNotFound = errors.New("поступление досок не найдено или уже отменено")
)

func (r *Repository) CreateBoardReceipt(ctx context.Context, orgID int64, receipt *domain.BoardReceipt) error {
	if len(receipt.Boards) == 0 {
		return errors.New("добавьте хотя бы одну позицию досок")
	}
	for i := range receipt.Boards {
		b := &receipt.Boards[i]
		if err := b.NormalizeVolume(); err != nil {
			return err
		}
	}
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	author, _, err := stockAuthor(ctx, tx, orgID, receipt.UserID, true)
	if err != nil {
		return err
	}
	receipt.OrganizationID, receipt.Author = orgID, author
	err = tx.QueryRow(ctx, `INSERT INTO board_receipts (organization_id, user_id, author, receipt_date, comment)
		VALUES ($1, $2, $3, COALESCE(NULLIF($4::text, '')::date, CURRENT_DATE), $5)
		RETURNING id, to_char(receipt_date, 'YYYY-MM-DD'), created_at`,
		orgID, receipt.UserID, author, receipt.Date, receipt.Comment).Scan(&receipt.ID, &receipt.Date, &receipt.CreatedAt)
	if err != nil {
		return err
	}
	if err := insertBoardsTx(ctx, tx, orgID, receipt.Boards, nil, &receipt.ID); err != nil {
		return err
	}
	// В журнале сохраняем исходное количество и номера, даже если весь остаток продан.
	if _, err := tx.Exec(ctx, `UPDATE board_receipts SET items=$3 WHERE organization_id=$1 AND id=$2`,
		orgID, receipt.ID, receipt.Boards); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) GetBoardReceipts(ctx context.Context, orgID int64, limit, offset int) ([]domain.BoardReceipt, error) {
	rows, err := r.db.Query(ctx, `SELECT id, organization_id, user_id, author, to_char(receipt_date, 'YYYY-MM-DD'),
		comment, created_at, cancelled_at, items FROM board_receipts
		WHERE organization_id=$1 ORDER BY id DESC LIMIT $2 OFFSET $3`, orgID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	receipts := make([]domain.BoardReceipt, 0)
	for rows.Next() {
		var b domain.BoardReceipt
		if err := rows.Scan(&b.ID, &b.OrganizationID, &b.UserID, &b.Author, &b.Date,
			&b.Comment, &b.CreatedAt, &b.CancelledAt, &b.Boards); err != nil {
			return nil, err
		}
		defaultBoardTypes(b.Boards)
		receipts = append(receipts, b)
	}
	return receipts, rows.Err()
}

// Снимки, записанные до появления типа доски, могли содержать только обрезные доски.
func defaultBoardTypes(boards []domain.Board) {
	for i := range boards {
		if boards[i].BoardType == "" {
			boards[i].BoardType = domain.BoardTypeEdged
		}
	}
}

func (r *Repository) CancelBoardReceipt(ctx context.Context, orgID, id, userID int64) error {
	// Эксклюзивная блокировка организации исключает одновременное создание заказа,
	// продажу, корректировку или сброс данных между проверкой и отменой.
	tx, err := r.beginNumberedWrite(ctx, orgID)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, _, err := adjustmentAuthor(ctx, tx, orgID, userID); err != nil {
		return err
	}
	var expected int64
	err = tx.QueryRow(ctx, `UPDATE board_receipts SET cancelled_at=now(), cancelled_by=$3
		WHERE organization_id=$1 AND id=$2 AND cancelled_at IS NULL
		RETURNING jsonb_array_length(items)`, orgID, id, userID).Scan(&expected)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBoardReceiptNotFound
	}
	if err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `UPDATE boards b SET count=0, volume_m3=0
		WHERE b.organization_id=$1 AND b.receipt_id=$2 AND NOT b.receipt_used
			AND NOT EXISTS (SELECT 1 FROM order_boards WHERE organization_id=$1 AND board_id=b.id)
			AND NOT EXISTS (SELECT 1 FROM sale_boards WHERE organization_id=$1 AND board_id=b.id)`, orgID, id)
	if err != nil {
		return err
	}
	if expected == 0 || result.RowsAffected() != expected {
		return ErrBoardReceiptUsed
	}
	return tx.Commit(ctx)
}
