// Пакет handler содержит HTTP-обработчики.
//
// Взаимодействие с бизнес-логикой осуществляется через интерфейс.
// Определите этот интерфейс здесь, по месту использования.
// Реализуйте все обработчики самостоятельно.
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gopherledger/internal/domain"
	"gopherledger/internal/stats"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// Handler хранит зависимость от бизнес-логики.
// Замените interface{} на свой интерфейс.
type Service interface {
	RegisterUser(login, password string) (string, error)
	LoginUser(login, password string) (string, error)
	CreateOrder(userID int64, number string) (*domain.Order, error)
	GetUserOrders(userID int64) ([]domain.Order, error)
	GetBalance(userID int64) (domain.Balance, error)
	Withdraw(userID int64, orderNumber string, sum float64) error
	GetWithdrawals(userID int64) ([]domain.Withdrawal, error)
	GetStats() (stats.Stats, error)
}
type Handler struct {
	svc Service
}

// New создаёт Handler.
func New(svc Service) *Handler {
	return &Handler{svc: svc}
}

// ---------------------------------------------------------------------------
// Вспомогательные функции для ответов - предоставлены
// ---------------------------------------------------------------------------

// writeError записывает JSON-ответ с ошибкой.
// Клиент видит только userMsg. Внутренние детали пишутся только в лог.
// Прочитайте ТЗ и создайте структуру тела ответа самостоятельно.
type errorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, userMsg string, internalErr error) {
	if internalErr != nil {
		log.Printf("ошибка code=%s status=%d: %v", code, status, internalErr)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// TODO: создайте структуру ответа и сериализуйте её
	_ = json.NewEncoder(w).Encode(errorResponse{Code: code, Message: userMsg})
}

// writeJSON записывает успешный JSON-ответ.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writeJSON: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Обработчики - реализуйте самостоятельно
// ---------------------------------------------------------------------------
type registerRequest struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}
type withdrawRequest struct {
	Order string  `json:"order"`
	Sum   float64 `json:"sum"`
}
type orderResponse struct {
	Number     string    `json:"number"`
	Status     string    `json:"status"`
	Accrual    float64   `json:"accrual,omitempty"`
	UploadedAt time.Time `json:"uploaded_at"`
}
type withdrawalResponse struct {
	Order       string    `json:"order"`
	Sum         float64   `json:"sum"`
	ProcessedAt time.Time `json:"processed_at"`
}

func parseJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("unexpected extra JSON")
	}
	return nil
}

// Register обрабатывает POST /api/user/register.
// При успехе: 200 OK, заголовок Authorization с токеном.
// При дублировании логина: 409 Conflict.
// При некорректных данных: 400 Bad Request.
func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := parseJSON(r, &req); err != nil || req.Login == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "некорректные данные", err)
		return
	}
	token, err := h.svc.RegisterUser(req.Login, req.Password)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrUserExists):
			writeError(w, http.StatusConflict, "user_exists", "пользователь уже существует", err)
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "некорректные данные", err)
		}
		return
	}
	w.Header().Set("Authorization", token)
	w.WriteHeader(http.StatusOK)
}

// Login обрабатывает POST /api/user/login.
// При успехе: 200 OK, заголовок Authorization с токеном.
// При неверных данных: 401 Unauthorized.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := parseJSON(r, &req); err != nil || req.Login == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "некорректные данные", err)
		return
	}
	token, err := h.svc.LoginUser(req.Login, req.Password)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "неверные логин или пароль", err)
		return
	}
	w.Header().Set("Authorization", token)
	w.WriteHeader(http.StatusOK)
}

// CreateOrder обрабатывает POST /api/user/orders.
// Тело запроса: номер заказа в виде обычного текста.
// 202 Accepted  - новый заказ принят в обработку.
// 200 OK        - заказ уже загружен этим пользователем.
// 409 Conflict  - заказ принадлежит другому пользователю.
// 422 Unprocessable Entity - номер не прошёл проверку Луна.
func (h *Handler) CreateOrder(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_token", "требуется авторизация", nil)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "некорректные данные", err)
		return
	}
	number := strings.TrimSpace(string(body))
	if number == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "некорректные данные", nil)
		return
	}
	_, err = h.svc.CreateOrder(userID, number)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrInvalidOrder):
			writeError(w, http.StatusUnprocessableEntity, "invalid_order", "неверный номер заказа", err)
		case errors.Is(err, domain.ErrOrderOwnedByUser):
			w.WriteHeader(http.StatusOK)
		case errors.Is(err, domain.ErrOrderExists):
			writeError(w, http.StatusConflict, "order_conflict", "заказ принадлежит другому пользователю", err)
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "некорректные данные", err)
		}
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// GetOrders обрабатывает GET /api/user/orders.
// 200 OK с JSON-массивом заказов или 204 No Content если заказов нет.
func (h *Handler) GetOrders(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_token", "требуется авторизация", nil)
		return
	}
	orders, err := h.svc.GetUserOrders(userID)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			writeError(w, http.StatusNotFound, "user_not_found", "пользователь не найден", err)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "внутренняя ошибка", err)
		return
	}
	if len(orders) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	resp := make([]orderResponse, 0, len(orders))
	for _, o := range orders {
		r := orderResponse{
			Number:     o.Number,
			Status:     o.Status,
			UploadedAt: o.UploadedAt,
		}
		if o.Status == domain.OrderStatusProcessed {
			r.Accrual = o.Accrual
		}
		resp = append(resp, r)
	}
	writeJSON(w, http.StatusOK, resp)
}

// GetBalance обрабатывает GET /api/user/balance.
func (h *Handler) GetBalance(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_token", "требуется авторизация", nil)
		return
	}
	bal, err := h.svc.GetBalance(userID)
	if err != nil {
		writeError(w, http.StatusNotFound, "user_not_found", "пользователь не найден", err)
		return
	}
	writeJSON(w, http.StatusOK, bal)
}

// Withdraw обрабатывает POST /api/user/balance/withdraw.
// 200 OK при успехе.
// 402 Payment Required при нехватке баллов.
// 422 Unprocessable Entity при неверном номере заказа.
func (h *Handler) Withdraw(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_token", "требуется авторизация", nil)
		return
	}
	var req withdrawRequest
	if err := parseJSON(r, &req); err != nil || strings.TrimSpace(req.Order) == "" || req.Sum <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "некорректные данные", err)
		return
	}
	req.Order = strings.TrimSpace(req.Order)
	if err := h.svc.Withdraw(userID, req.Order, req.Sum); err != nil {
		switch {
		case errors.Is(err, domain.ErrInvalidOrder):
			writeError(w, http.StatusUnprocessableEntity, "invalid_order", "неверный номер заказа", err)
		case errors.Is(err, domain.ErrInsufficientFunds):
			writeError(w, http.StatusPaymentRequired, "insufficient_funds", "недостаточно баллов", err)
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "некорректные данные", err)
		}
		return
	}
	w.WriteHeader(http.StatusOK)
}

// GetWithdrawals обрабатывает GET /api/user/withdrawals.
// 200 OK с массивом или 204 No Content если списаний нет.
func (h *Handler) GetWithdrawals(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_token", "требуется авторизация", nil)
		return
	}
	items, err := h.svc.GetWithdrawals(userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "внутренняя ошибка", err)
		return
	}
	if len(items) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	resp := make([]withdrawalResponse, 0, len(items))
	for _, it := range items {
		resp = append(resp, withdrawalResponse{
			Order:       it.OrderNumber,
			Sum:         it.Sum,
			ProcessedAt: it.ProcessedAt,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

// ExportStats обрабатывает POST /api/stats/export.
// Собирает статистику системы и записывает её в текстовый файл stats.txt
// в корне проекта. Возвращает 200 OK при успехе.
//
// Файл должен содержать:
//   - общее число зарегистрированных пользователей
//   - общее число заказов и их распределение по статусам
//   - суммарное количество начисленных баллов
//   - суммарное количество списанных баллов
//   - время генерации отчёта
//
// Для работы с файлами используйте пакет os (неделя 8).
func (h *Handler) ExportStats(w http.ResponseWriter, r *http.Request) {
	st, err := h.svc.GetStats()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "внутренняя ошибка", err)
		return
	}
	f, err := os.Create("stats.txt")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "file_error", "не удалось создать файл", err)
		return
	}
	defer f.Close()

	lines := []string{
		"Gopherledger stats",
		st.GeneratedAt.UTC().Format(time.RFC3339),
		"users: " + strconv.Itoa(st.Users),
		"orders: " + strconv.Itoa(st.OrdersTotal),
		"new: " + strconv.Itoa(st.OrdersNew),
		"processing: " + strconv.Itoa(st.OrdersProcessing),
		"invalid: " + strconv.Itoa(st.OrdersInvalid),
		"processed: " + strconv.Itoa(st.OrdersProcessed),
		"accrual: " + fmt.Sprintf("%.2f", st.TotalAccrual),
		"withdrawn: " + fmt.Sprintf("%.2f", st.TotalWithdrawn),
	}
	for _, line := range lines {
		_, _ = f.WriteString(line + "\n")
	}
	w.WriteHeader(http.StatusOK)
}

// ---------------------------------------------------------------------------
// Вспомогательная функция для работы с контекстом - предоставлена
// ---------------------------------------------------------------------------

type contextKey string

const CtxKeyUserID contextKey = "userID"

// UserIDFromContext извлекает ID аутентифицированного пользователя из контекста.
// Возвращает 0, false если значение отсутствует.
func UserIDFromContext(ctx context.Context) (int64, bool) {
	v := ctx.Value(CtxKeyUserID)
	if v == nil {
		return 0, false
	}
	id, ok := v.(int64)
	return id, ok
}
