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

// GetOrderLines возвращает позиции заказа с названием и размерами досок.
// LEFT JOIN + COALESCE: накладная строится, даже если доска когда-то пропала со склада.
func (r *Repository) GetOrderLines(ctx context.Context, orgID int64, orderID int64) ([]domain.OrderLine, error) {
	const q = `
		SELECT COALESCE(b.id, 0), COALESCE(b.position_number, 0),
		       COALESCE(b.species, ''), COALESCE(b.grade, ''),
		       COALESCE(b.height_mm, 0), COALESCE(b.width_mm, 0), COALESCE(b.length_mm, 0),
		       ob.count, COALESCE(ob.volume_m3, 0), COALESCE(ob.price, 0)
		FROM order_boards ob
		LEFT JOIN boards b ON b.id = ob.board_id AND b.organization_id = ob.organization_id
		WHERE ob.organization_id = $1 AND ob.order_id = $2
		ORDER BY ob.id`

	rows, err := r.db.Query(ctx, q, orgID, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var lines []domain.OrderLine
	for rows.Next() {
		var l domain.OrderLine
		if err := rows.Scan(&l.BoardID, &l.PositionNumber, &l.Species, &l.Grade, &l.HeightMM, &l.WidthMM, &l.LengthMM, &l.Count, &l.VolumeM3, &l.Price); err != nil {
			return nil, err
		}
		lines = append(lines, l)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	fw, err := r.db.Query(ctx, `SELECT kind,volume_m3,price FROM order_firewood WHERE organization_id = $1 AND order_id=$2 ORDER BY id`, orgID, orderID)
	if err != nil {
		return nil, err
	}
	defer fw.Close()
	for fw.Next() {
		var l domain.OrderLine
		if err = fw.Scan(&l.FirewoodKind, &l.VolumeM3, &l.Price); err != nil {
			return nil, err
		}
		lines = append(lines, l)
	}
	return lines, fw.Err()
}

// GetContractorName возвращает название клиента.
func (r *Repository) GetContractorName(ctx context.Context, orgID int64, id int64) (string, error) {
	var name string
	err := r.db.QueryRow(ctx, `SELECT name FROM contractors WHERE organization_id = $1 AND id = $2`, orgID, id).Scan(&name)
	return name, err
}
