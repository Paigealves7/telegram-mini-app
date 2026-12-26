package repository

import (
	"context"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5"
)

// GetOrderAuthor возвращает автора заказа, пока он мастер или руководитель
// именно этой организации. Закрывающий продажу и получатель PDF могут отличаться.
func (r *Repository) GetOrderAuthor(ctx context.Context, orgID, orderID int64) (*domain.User, error) {
	const q = `
		SELECT u.id, u.username, u.display_name, COALESCE(m.role::text, '')
		FROM orders o
		JOIN users u ON u.id = o.master_id
		LEFT JOIN organization_members m ON m.organization_id = o.organization_id AND m.user_id = o.master_id
		WHERE o.organization_id = $1 AND o.id = $2`
	var author domain.User
	if err := r.db.QueryRow(ctx, q, orgID, orderID).Scan(&author.ID, &author.Username, &author.DisplayName, &author.Role); err != nil {
		return nil, err
	}
	// Как в availableOrganizations: у супер-админа без явного членства
	// роль руководителя. Логин нужен только для проверки этого исключения.
	if author.Role == "" && author.IsSuperAdmin() {
		author.Role = domain.RoleManager
	}
	if author.Role != domain.RoleManager && author.Role != domain.RoleMaster {
		return nil, pgx.ErrNoRows
	}
	return &author, nil
}

// GetOrderLines читает снимки на момент заказа. Перед выдачей строк повторно
// проверяем статус на случай отмены после загрузки шапки накладной.
func (r *Repository) GetOrderLines(ctx context.Context, orgID int64, orderID int64) ([]domain.OrderLine, error) {
	boards, err := r.GetOrderItems(ctx, orgID, orderID)
	if err != nil {
		return nil, err
	}
	firewood, err := firewoodOrderItems(ctx, r.db, orgID, orderID)
	if err != nil {
		return nil, err
	}
	o := domain.Order{ID: orderID}
	if err := loadTimber(ctx, r.db, orgID, []int64{orderID}, map[int64]*domain.Order{orderID: &o}); err != nil {
		return nil, err
	}
	var status domain.OrderStatus
	if err := r.db.QueryRow(ctx, `SELECT status FROM orders WHERE organization_id = $1 AND id = $2`, orgID, orderID).Scan(&status); err != nil {
		return nil, err
	}
	if status == domain.OrderStatusCanceled {
		return nil, ErrOrderCanceledPDF
	}
	lines := make([]domain.OrderLine, 0, len(boards)+len(o.LogItems)+len(o.PoleItems)+len(firewood))
	for _, b := range boards {
		lines = append(lines, domain.OrderLine{
			BoardID: b.BoardID, PositionNumber: b.PositionNumber, Species: b.Species, Grade: b.Grade, BoardType: b.BoardType,
			HeightMM: int64(b.HeightMM), WidthMM: int64(b.WidthMM), LengthMM: int64(b.LengthMM),
			Count: int64(b.Count), VolumeM3: b.VolumeM3, Price: b.Price, LineTotal: b.LineTotal,
		})
	}
	for _, i := range o.LogItems {
		lines = append(lines, domain.OrderLine{Kind: "log", PositionNumber: i.PositionNumber, Species: i.Species, LengthMM: int64(i.LengthMM), DiameterMM: int64(i.DiameterMM), Count: int64(i.Count), VolumeM3: i.VolumeM3, Price: i.Price, LineTotal: &i.Amount})
	}
	for _, i := range o.PoleItems {
		lines = append(lines, domain.OrderLine{Kind: "pole", Species: i.Species, LengthMM: int64(i.LengthMM), DiameterMM: int64(i.DiameterMM), Count: int64(i.Count), Price: i.Price, LineTotal: &i.Amount})
	}
	for _, f := range firewood {
		lines = append(lines, domain.OrderLine{FirewoodKind: f.Kind, VolumeM3: f.VolumeM3, Price: f.Price})
	}
	return lines, nil
}

// GetContractorName возвращает название клиента.
func (r *Repository) GetContractorName(ctx context.Context, orgID int64, id int64) (string, error) {
	var name string
	err := r.db.QueryRow(ctx, `SELECT name FROM contractors WHERE organization_id = $1 AND id = $2`, orgID, id).Scan(&name)
	return name, err
}
