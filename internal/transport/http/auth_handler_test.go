package http

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"telegram-mini-app/internal/domain"

	"github.com/jackc/pgx/v5/pgconn"
)

type occupiedLogin struct {
	created, added bool
}

func (s *occupiedLogin) CreateUser(context.Context, string, string, domain.Role) (*domain.User, error) {
	s.created = true
	return nil, fmt.Errorf("создание пользователя: %w", &pgconn.PgError{Code: "23505"})
}

func (s *occupiedLogin) AddOrganizationMember(context.Context, int64, int64, domain.Role) error {
	s.added = true
	return nil
}

func TestRegisterOccupiedLoginDoesNotGrantMembership(t *testing.T) {
	const secret = "test_secret"
	token, err := generateToken(&Claims{UserID: 7, OrganizationID: 2, Role: "manager"}, []byte(secret), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	store := &occupiedLogin{}
	handler := AuthMiddleware(secret)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		registerEmployee(w, r, store)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(`{"username":"existing","password":"correct-password"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if !store.created || store.added || rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "код приглашения") {
		t.Fatalf("создание=%t, добавление=%t, статус=%d, ответ=%q", store.created, store.added, rec.Code, rec.Body.String())
	}
}

func TestLogin_InvalidRequestBody(t *testing.T) {
	// Добавили второй аргумент - моковый секрет "test_secret"
	handler := NewAuthHandler(nil, "test_secret")

	// Отправляем некорректный JSON
	invalidJSON := []byte(`{"username": "admin", "password":}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBuffer(invalidJSON))
	rec := httptest.NewRecorder()

	handler.Login(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("ожидался статус %d, получен %d", http.StatusBadRequest, rec.Code)
	}
}

func TestAuthMiddleware_MissingToken(t *testing.T) {
	// Проверяем, что middleware блокирует запросы без заголовка Authorization
	nextHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// AuthMiddleware теперь функция-фабрика:
	// сначала передаем моковый секрет, затем оборачиваем хендлер
	protectedHandler := AuthMiddleware("test_secret")(nextHandler)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/contractors", nil)
	rec := httptest.NewRecorder()

	protectedHandler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("ожидался статус %d для незащищенного запроса, получен %d", http.StatusUnauthorized, rec.Code)
	}
}
