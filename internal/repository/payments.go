package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

// Сумма заказа = сумма позиций (столбы поштучно, остальное за м³, по копейкам) + доставка + допы. Совпадает с продажей и накладной.
// Запросы используют алиас таблицы заказов o.
const (
	// NUMERIC округляет каждую строку до копеек, половины от нуля, как domain.LineCents.
	orderTotalExpr = `(COALESCE((SELECT SUM(ROUND(ob.price * ob.volume_m3, 2)) FROM order_boards ob WHERE ob.order_id = o.id AND ob.organization_id = o.organization_id), 0)
		+ COALESCE((SELECT SUM(ROUND(f.price * f.volume_m3, 2)) FROM order_firewood f WHERE f.order_id = o.id AND f.organization_id = o.organization_id), 0)
		+ COALESCE((SELECT SUM(l.amount) FROM order_logs l WHERE l.organization_id=o.organization_id AND l.order_id=o.id),0)
		+ COALESCE((SELECT SUM(p.amount) FROM order_poles p WHERE p.organization_id=o.organization_id AND p.order_id=o.id),0)
		+ COALESCE(o.delivery_price, 0) + COALESCE(o.extra_price, 0))`
	orderPaidExpr = `COALESCE((SELECT SUM(p.amount) FROM order_payments p WHERE p.order_id = o.id AND p.organization_id = o.organization_id), 0)`
)

var (
	ErrPaymentTooLarge  = errors.New("оплата больше остатка по заказу")
	ErrOrderCanceledPay = errors.New("заказ отменён: оплату принять нельзя")
)

func money(v float64) string {
	return strings.Replace(fmt.Sprintf("%.2f", v), ".", ",", 1)
}

// AddPayment записывает оплату. Переплатить заказ нельзя: так ловятся опечатки в сумме.
func (r *Repository) AddPayment(ctx context.Context, orgID int64, orderID int64, amount float64, note string, userID int64) (*domain.Payment, error) {
	if !domain.ValidMoney(amount) || amount <= 0 {
		return nil, ErrInvalidAmount
	}
	tx, err := r.beginOrgWrite(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	payment, err := addPaymentTx(ctx, tx, orgID, orderID, amount, note, userID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return payment, nil
}

func addPaymentTx(ctx context.Context, tx pgx.Tx, orgID, orderID int64, amount float64, note string, userID int64) (*domain.Payment, error) {
	var status domain.OrderStatus
	if err := tx.QueryRow(ctx, `SELECT status FROM orders WHERE organization_id = $1 AND id = $2 FOR UPDATE`, orgID, orderID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOrderNotFound
		}
		return nil, err
	}
	if status == domain.OrderStatusCanceled {
		return nil, ErrOrderCanceledPay
	}

	var total, paid float64
	if err := tx.QueryRow(ctx, `SELECT `+orderTotalExpr+`, `+orderPaidExpr+` FROM orders o WHERE o.organization_id = $1 AND o.id = $2`, orgID, orderID).Scan(&total, &paid); err != nil {
		return nil, err
	}
	remaining := domain.Cents(total) - domain.Cents(paid)
	if remaining <= 0 {
		return nil, fmt.Errorf("%w: заказ уже оплачен полностью", ErrPaymentTooLarge)
	}
	if domain.Cents(amount) > remaining {
		return nil, fmt.Errorf("%w: осталось %s ₽", ErrPaymentTooLarge, money(domain.Rubles(remaining)))
	}

	p := domain.Payment{OrderID: orderID, Amount: amount, Note: note, CreatedBy: userID}
	err := tx.QueryRow(ctx, `INSERT INTO order_payments (organization_id, order_id, amount, note, created_by) VALUES ($1, $2, $3, $4, $5) RETURNING id, created_at`,
		orgID, orderID, amount, note, userID).Scan(&p.ID, &p.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// GetOrderPayments возвращает итоги по заказу и историю оплат.
func (r *Repository) GetOrderPayments(ctx context.Context, orgID int64, orderID int64) (*domain.OrderPayments, error) {
	res := domain.OrderPayments{OrderID: orderID, Payments: []domain.Payment{}}
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `SELECT o.order_number, o.contractor_id, o.status, `+orderTotalExpr+` FROM orders o WHERE o.organization_id = $1 AND o.id = $2`, orgID, orderID).
		Scan(&res.OrderNumber, &res.ContractorID, &res.Status, &res.TotalPrice)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOrderNotFound
		}
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id, order_id, amount, note, COALESCE(created_by, 0), created_at FROM order_payments WHERE organization_id = $1 AND order_id = $2 ORDER BY id`, orgID, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// Итог и список должны совпадать, даже если между запросами внесли оплату.
	var paid int64
	for rows.Next() {
		var p domain.Payment
		if err := rows.Scan(&p.ID, &p.OrderID, &p.Amount, &p.Note, &p.CreatedBy, &p.CreatedAt); err != nil {
			return nil, err
		}
		res.Payments = append(res.Payments, p)
		paid += domain.Cents(p.Amount)
	}
	res.PaidAmount = domain.Rubles(paid)
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &res, nil
}

// DeletePayment удаляет ошибочную оплату. Возвращает false, если её нет.
func (r *Repository) DeletePayment(ctx context.Context, orgID int64, id int64) (bool, error) {
	tx, err := r.beginOrgWrite(ctx, orgID)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM order_payments WHERE organization_id = $1 AND id = $2`, orgID, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, tx.Commit(ctx)
}

// GetDebts возвращает завершённые заказы с неоплаченным остатком.
func (r *Repository) GetDebts(ctx context.Context, orgID int64) ([]domain.DebtOrder, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, order_number, contractor_id, created_at, total, paid FROM (
			SELECT o.id, o.order_number, o.contractor_id, o.created_at, `+orderTotalExpr+` AS total, `+orderPaidExpr+` AS paid
			FROM orders o WHERE o.organization_id = $1 AND o.status = 'completed'
		) t WHERE total > paid ORDER BY contractor_id, id`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.DebtOrder, 0)
	for rows.Next() {
		var d domain.DebtOrder
		if err := rows.Scan(&d.OrderID, &d.OrderNumber, &d.ContractorID, &d.CreatedAt, &d.Total, &d.Paid); err != nil {
			return nil, err
		}
		d.Due = domain.Rubles(domain.Cents(d.Total) - domain.Cents(d.Paid))
		out = append(out, d)
	}
	return out, rows.Err()
}
