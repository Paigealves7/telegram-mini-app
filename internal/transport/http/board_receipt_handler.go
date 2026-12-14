package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
)

type receiptBoard struct {
	HeightMM int    `json:"height_mm"`
	WidthMM  int    `json:"width_mm"`
	LengthMM int    `json:"length_mm"`
	Species  string `json:"species"`
	Grade    string `json:"grade"`
	Count    int    `json:"count"`
}

func (b receiptBoard) board() (domain.Board, error) {
	b.Species, b.Grade = strings.TrimSpace(b.Species), strings.TrimSpace(b.Grade)
	if b.Species == "" {
		return domain.Board{}, errors.New("укажите породу досок")
	}
	if utf8.RuneCountInString(b.Species) > 64 || utf8.RuneCountInString(b.Grade) > 64 {
		return domain.Board{}, errors.New("порода и сорт могут содержать до 64 символов каждый")
	}
	if err := domain.ValidatePDFText(b.Species, b.Grade); err != nil {
		return domain.Board{}, err
	}
	// Считаем в мм³ и округляем всю позицию один раз до 0,001 м³ (NUMERIC(12,3)).
	const mm3PerLitre int64 = 1_000_000
	const maxMM3 = 1_000_000_000_000*mm3PerLitre - mm3PerLitre/2 - 1
	mm3 := int64(1)
	for _, n := range []int{b.HeightMM, b.WidthMM, b.LengthMM, b.Count} {
		if n <= 0 || n > math.MaxInt32 {
			return domain.Board{}, errors.New("размеры и количество должны быть положительными целыми числами до 2147483647")
		}
		if mm3 > maxMM3/int64(n) {
			return domain.Board{}, errors.New("слишком большой объём досок")
		}
		mm3 *= int64(n)
	}
	litres := (mm3 + mm3PerLitre/2) / mm3PerLitre
	if litres == 0 {
		return domain.Board{}, errors.New("объём досок после округления равен нулю")
	}
	return domain.Board{
		HeightMM: b.HeightMM, WidthMM: b.WidthMM, LengthMM: b.LengthMM,
		Species: b.Species, Grade: b.Grade, Count: b.Count, VolumeM3: float64(litres) / 1000,
	}, nil
}

func readBoardReceipt(body io.Reader, userID int64) (*domain.BoardReceipt, error) {
	var req struct {
		Date    string         `json:"date"`
		Comment string         `json:"comment"`
		Boards  []receiptBoard `json:"boards"`
	}
	dec := json.NewDecoder(body)
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("некорректный JSON")
	}
	if len(req.Boards) < 1 || len(req.Boards) > 100 {
		return nil, errors.New("добавьте от 1 до 100 позиций досок")
	}
	if req.Date == "" {
		req.Date = time.Now().Format(time.DateOnly)
	}
	if _, err := parseDate(req.Date); err != nil {
		return nil, err
	}
	req.Comment = strings.TrimSpace(req.Comment)
	if utf8.RuneCountInString(req.Comment) > 500 || strings.ContainsRune(req.Comment, 0) {
		return nil, errors.New("укажите комментарий до 500 символов без нулевого символа")
	}
	receipt := &domain.BoardReceipt{Date: req.Date, Comment: req.Comment, UserID: userID, Boards: make([]domain.Board, len(req.Boards))}
	for i, input := range req.Boards {
		board, err := input.board()
		if err != nil {
			return nil, fmt.Errorf("позиция %d: %w", i+1, err)
		}
		receipt.Boards[i] = board
	}
	return receipt, nil
}

func (h *BoardHandler) CreateReceipt(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	user, _ := currentUser(r)
	receipt, err := readBoardReceipt(r.Body, user.UserID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.repo.CreateBoardReceipt(r.Context(), orgID, receipt); err != nil {
		adminResult(w, r, "не удалось внести доски", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(receipt)
}

func (h *BoardHandler) ListReceipts(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	limit, offset := pageParams(r, 50, 100)
	receipts, err := h.repo.GetBoardReceipts(r.Context(), orgID, limit, offset)
	if err != nil {
		serverError(w, r, "не удалось получить историю внесения досок", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(receipts)
}

func (h *BoardHandler) CancelReceipt(w http.ResponseWriter, r *http.Request) {
	orgID, ok := requireOrgID(w, r)
	if !ok {
		return
	}
	id, ok := recordID(w, r, "id")
	if !ok {
		return
	}
	user, _ := currentUser(r)
	err := h.repo.CancelBoardReceipt(r.Context(), orgID, id, user.UserID)
	switch {
	case errors.Is(err, repository.ErrBoardReceiptNotFound):
		http.Error(w, repository.ErrBoardReceiptNotFound.Error(), http.StatusNotFound)
	case errors.Is(err, repository.ErrBoardReceiptUsed):
		http.Error(w, repository.ErrBoardReceiptUsed.Error(), http.StatusConflict)
	default:
		adminResult(w, r, "не удалось отменить внесение досок", err)
	}
}
