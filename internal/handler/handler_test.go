package handler

// Напишите тесты для HTTP-обработчиков.
//
// Используйте пакет net/http/httptest:
// https://pkg.go.dev/net/http/httptest
//
// Для тестирования без реального сервиса реализуйте fakeService,
// который реализует локальный интерфейс service.
//
// Покройте тестами минимум:
//   - Register: успех, дублирование логина, пустые поля
//   - Login: успех, неверные данные
//   - CreateOrder: успех, неверный номер Луна, конфликты
//   - GetOrders: с заказами, без заказов
//   - GetBalance: успех
//   - Withdraw: успех, нехватка баллов
//   - GetWithdrawals: с записями, без записей
//   - ExportStats: успех, проверьте что файл создан на диске
import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopherledger/internal/domain"
	"gopherledger/internal/stats"
)

type fakeService struct {
	register func(string, string) (string, error)
	login    func(string, string) (string, error)
	create   func(int64, string) (*domain.Order, error)
	orders   func(int64) ([]domain.Order, error)
	balance  func(int64) (domain.Balance, error)
	withdraw func(int64, string, float64) error
	wds      func(int64) ([]domain.Withdrawal, error)
	st       func() (stats.Stats, error)
}

func (f fakeService) RegisterUser(login, password string) (string, error) {
	return f.register(login, password)
}
func (f fakeService) LoginUser(login, password string) (string, error) {
	return f.login(login, password)
}
func (f fakeService) CreateOrder(userID int64, number string) (*domain.Order, error) {
	return f.create(userID, number)
}
func (f fakeService) GetUserOrders(userID int64) ([]domain.Order, error) {
	return f.orders(userID)
}
func (f fakeService) GetBalance(userID int64) (domain.Balance, error) {
	return f.balance(userID)
}
func (f fakeService) Withdraw(userID int64, orderNumber string, sum float64) error {
	return f.withdraw(userID, orderNumber, sum)
}
func (f fakeService) GetWithdrawals(userID int64) ([]domain.Withdrawal, error) {
	return f.wds(userID)
}
func (f fakeService) GetStats() (stats.Stats, error) { return f.st() }

func TestRegister(t *testing.T) {
	tests := []struct {
		name          string
		body          string
		status        int
		authorization bool
		serviceErr    error
	}{
		{name: "success", body: `{"login":"alice","password":"secret"}`, status: http.StatusOK, authorization: true},
		{name: "duplicate", body: `{"login":"alice","password":"secret"}`, status: http.StatusConflict, serviceErr: domain.ErrUserExists},
		{name: "empty", body: `{"login":"","password":""}`, status: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := fakeService{register: func(login, password string) (string, error) {
				if tt.serviceErr != nil {
					return "", tt.serviceErr
				}
				if login != "alice" || password != "secret" {
					t.Fatalf("unexpected request: %s %s", login, password)
				}
				return "token123", nil
			}}
			h := New(svc)
			req := httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(tt.body))
			w := httptest.NewRecorder()
			h.Register(w, req)
			if w.Code != tt.status {
				t.Fatalf("status=%d want %d body=%s", w.Code, tt.status, w.Body.String())
			}
			if tt.authorization && w.Header().Get("Authorization") != "token123" {
				t.Fatalf("missing auth header")
			}
		})
	}
}

func TestLogin(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		status int
		err    error
	}{
		{name: "success", body: `{"login":"alice","password":"secret"}`, status: http.StatusOK},
		{name: "wrong", body: `{"login":"alice","password":"bad"}`, status: http.StatusUnauthorized, err: domain.ErrInvalidPassword},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := fakeService{login: func(login, password string) (string, error) {
				if tt.err != nil {
					return "", tt.err
				}
				return "token456", nil
			}}
			h := New(svc)
			req := httptest.NewRequest(http.MethodPost, "/api/user/login", strings.NewReader(tt.body))
			w := httptest.NewRecorder()
			h.Login(w, req)
			if w.Code != tt.status {
				t.Fatalf("status=%d want %d", w.Code, tt.status)
			}
			if tt.err == nil && w.Header().Get("Authorization") != "token456" {
				t.Fatalf("missing auth header")
			}
		})
	}
}

func TestCreateOrder(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		err    error
		status int
	}{
		{name: "success", body: "79927398713", status: http.StatusAccepted},
		{name: "invalid luhn", body: "123", err: domain.ErrInvalidOrder, status: http.StatusUnprocessableEntity},
		{name: "owned", body: "79927398713", err: domain.ErrOrderOwnedByUser, status: http.StatusOK},
		{name: "conflict", body: "79927398713", err: domain.ErrOrderExists, status: http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := fakeService{create: func(userID int64, number string) (*domain.Order, error) {
				if tt.err != nil {
					return nil, tt.err
				}
				return &domain.Order{Number: number}, nil
			}}
			h := New(svc)
			req := httptest.NewRequest(http.MethodPost, "/api/user/orders", strings.NewReader(tt.body))
			req = req.WithContext(context.WithValue(req.Context(), CtxKeyUserID, int64(1)))
			w := httptest.NewRecorder()
			h.CreateOrder(w, req)
			if w.Code != tt.status {
				t.Fatalf("status=%d want %d body=%s", w.Code, tt.status, w.Body.String())
			}
		})
	}
}

func TestGetOrders(t *testing.T) {
	orders := []domain.Order{{Number: "79927398713", Status: domain.OrderStatusProcessed, Accrual: 10, UploadedAt: time.Unix(1, 0)}}
	svc := fakeService{orders: func(int64) ([]domain.Order, error) { return orders, nil }}
	h := New(svc)
	req := httptest.NewRequest(http.MethodGet, "/api/user/orders", nil)
	req = req.WithContext(context.WithValue(req.Context(), CtxKeyUserID, int64(1)))
	w := httptest.NewRecorder()
	h.GetOrders(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var got []orderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Number != "79927398713" {
		t.Fatalf("unexpected response: %+v", got)
	}

	svc = fakeService{orders: func(int64) ([]domain.Order, error) { return nil, nil }}
	h = New(svc)
	w = httptest.NewRecorder()
	h.GetOrders(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestGetBalance(t *testing.T) {
	svc := fakeService{balance: func(int64) (domain.Balance, error) { return domain.Balance{Current: 3, Withdrawn: 1}, nil }}
	h := New(svc)
	req := httptest.NewRequest(http.MethodGet, "/api/user/balance", nil)
	req = req.WithContext(context.WithValue(req.Context(), CtxKeyUserID, int64(1)))
	w := httptest.NewRecorder()
	h.GetBalance(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	var got domain.Balance
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Current != 3 || got.Withdrawn != 1 {
		t.Fatalf("unexpected balance: %+v", got)
	}
}

func TestWithdraw(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
	}{
		{name: "success", status: http.StatusOK},
		{name: "insufficient", err: domain.ErrInsufficientFunds, status: http.StatusPaymentRequired},
		{name: "invalid", err: domain.ErrInvalidOrder, status: http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := fakeService{withdraw: func(int64, string, float64) error { return tt.err }}
			h := New(svc)
			req := httptest.NewRequest(http.MethodPost, "/api/user/balance/withdraw", strings.NewReader(`{"order":"79927398713","sum":10}`))
			req = req.WithContext(context.WithValue(req.Context(), CtxKeyUserID, int64(1)))
			w := httptest.NewRecorder()
			h.Withdraw(w, req)
			if w.Code != tt.status {
				t.Fatalf("status=%d want %d body=%s", w.Code, tt.status, w.Body.String())
			}
		})
	}
}

func TestGetWithdrawals(t *testing.T) {
	items := []domain.Withdrawal{{OrderNumber: "79927398713", Sum: 5, ProcessedAt: time.Unix(1, 0)}}
	svc := fakeService{wds: func(int64) ([]domain.Withdrawal, error) { return items, nil }}
	h := New(svc)
	req := httptest.NewRequest(http.MethodGet, "/api/user/withdrawals", nil)
	req = req.WithContext(context.WithValue(req.Context(), CtxKeyUserID, int64(1)))
	w := httptest.NewRecorder()
	h.GetWithdrawals(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	var got []withdrawalResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Order != "79927398713" {
		t.Fatalf("unexpected withdrawals: %+v", got)
	}

	svc = fakeService{wds: func(int64) ([]domain.Withdrawal, error) { return nil, nil }}
	h = New(svc)
	w = httptest.NewRecorder()
	h.GetWithdrawals(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestExportStats(t *testing.T) {
	dir := t.TempDir()
	cwd, _ := os.Getwd()
	defer os.Chdir(cwd)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	svc := fakeService{st: func() (stats.Stats, error) {
		return stats.Stats{Users: 1, OrdersTotal: 2, GeneratedAt: time.Unix(1, 0)}, nil
	}}
	h := New(svc)
	req := httptest.NewRequest(http.MethodPost, "/api/stats/export", nil)
	w := httptest.NewRecorder()
	h.ExportStats(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "stats.txt")); err != nil {
		t.Fatalf("stats file not created: %v", err)
	}
}

func TestUserIDFromContext(t *testing.T) {
	ctx := context.WithValue(context.Background(), CtxKeyUserID, int64(42))
	id, ok := UserIDFromContext(ctx)
	if !ok || id != 42 {
		t.Fatalf("unexpected result: %d %v", id, ok)
	}
}

func TestWriteErrorFormat(t *testing.T) {
	rec := httptest.NewRecorder()
	writeError(rec, http.StatusBadRequest, "bad", "msg", errors.New("x"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", rec.Code)
	}
	var got errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Code != "bad" || got.Message != "msg" {
		t.Fatalf("unexpected error body: %+v", got)
	}
}

func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, map[string]string{"ok": "1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if !reflect.DeepEqual(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("content-type missing")
	}
}
