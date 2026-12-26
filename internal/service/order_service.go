package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"strings"
	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
	"time"
)

type OrderService struct {
	repo         *repository.Repository
	salesService *SalesService
	botService   *BotService // Добавили сервис уведомлений
}

func NewOrderService(repo *repository.Repository, salesService *SalesService, botService *BotService) *OrderService {
	return &OrderService{repo: repo, salesService: salesService, botService: botService}
}

func (s *OrderService) CreateOrder(ctx context.Context, orgID int64, order *domain.Order, items []domain.OrderItem) (*domain.Order, error) {
	createdOrder, err := s.repo.CreateOrder(ctx, orgID, order, items)
	if err != nil {
		return nil, err
	}

	client, clientErr := s.repo.GetContractorName(ctx, orgID, createdOrder.ContractorID)
	lines, linesErr := s.repo.GetOrderLines(ctx, orgID, createdOrder.ID)
	if clientErr != nil || strings.TrimSpace(client) == "" {
		client = "Имя клиента недоступно"
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "<b>Новая заявка №%d</b>\nПокупатель: %s\n\n<b>Состав заказа:</b>\n", createdOrder.OrderNumber, html.EscapeString(client))
	if linesErr != nil {
		log.Printf("ORDER %d: не удалось загрузить позиции уведомления: %v", createdOrder.ID, linesErr)
		msg.WriteString("Состав временно недоступен.")
	} else if len(lines) == 0 {
		msg.WriteString("Позиции ещё не добавлены.")
	} else {
		for _, line := range lines {
			if line.Kind == "pole" {
				fmt.Fprintf(&msg, "• %s — %s шт\n", html.EscapeString(itemTitle(line)), formatInt(line.Count))
				continue
			}
			count := ""
			if line.FirewoodKind == "" {
				count = formatInt(line.Count) + " шт "
			}
			fmt.Fprintf(&msg, "• %s — %s(%s м³)\n", html.EscapeString(itemTitle(line)), count, formatVolume(line.VolumeM3))
		}
	}
	label := "Сумма"
	if createdOrder.Readiness < 100 {
		label = "Предварительная сумма"
	}
	fmt.Fprintf(&msg, "\n<b>%s:</b> %s ₽", label, formatMoney(createdOrder.TotalPrice))
	s.botService.NotifyAsync(createdOrder.MasterID, msg.String())

	return createdOrder, nil
}

func (s *OrderService) CompleteOrder(ctx context.Context, orgID, orderID, userID int64, expected time.Time) error {
	// Вся работа (проверка статуса, продажа, смена статуса) выполняется одной транзакцией в репозитории.
	order, err := s.repo.CompleteOrder(ctx, orgID, orderID, userID, expected)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrOrderNotFound),
			errors.Is(err, repository.ErrOrderChanged),
			errors.Is(err, repository.ErrOrderClosed),
			errors.Is(err, repository.ErrOrderEmpty),
			errors.Is(err, repository.ErrStockChanged),
			errors.Is(err, repository.ErrInvalidAmount),
			errors.Is(err, repository.ErrInsufficientStock),
			errors.Is(err, repository.ErrInsufficientLogs),
			errors.Is(err, repository.ErrLogNotFound),
			errors.Is(err, repository.ErrInvalidPole),
			errors.Is(err, repository.ErrBoardNotFound):
			return err
		default:
			log.Printf("COMPLETE ORDER #%d: %v", orderID, err)
			return errors.New("не удалось завершить заказ, попробуйте ещё раз")
		}
	}

	// Уведомляем мастера об успешном завершении
	msg := fmt.Sprintf("<b>Заявка №%d завершена</b>\nМатериалы списаны со склада, продажа проведена.", order.OrderNumber)
	s.botService.NotifyAsync(order.MasterID, msg)

	return nil
}
