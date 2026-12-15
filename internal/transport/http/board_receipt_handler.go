package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"telegram-mini-app/internal/domain"
	"telegram-mini-app/internal/repository"
)

type receiptBoard struct {
	HeightMM  int     `json:"height_mm"`
	WidthMM   int     `json:"width_mm"`
	LengthMM  int     `json:"length_mm"`
	Species   string  `json:"species"`
	Grade     string  `json:"grade"`
	Count     int     `json:"count"`
	BoardType string  `json:"board_type"`
	VolumeM3  float64 `json:"volume_m3"`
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
	board := domain.Board{
		HeightMM: b.HeightMM, WidthMM: b.WidthMM, LengthMM: b.LengthMM,
		Species: b.Species, Grade: b.Grade, Count: b.Count,
		BoardType: b.BoardType, VolumeM3: b.VolumeM3,
	}
	if err := board.NormalizeVolume(); err != nil {
		return domain.Board{}, err
	}
	return board, nil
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
