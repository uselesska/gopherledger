package service

// Напишите тесты для бизнес-логики.
//
// Для тестирования без реального хранилища реализуйте fakeStore -
// структуру, которая реализует интерфейс, определённый вами в пакете service.
// (domain.Repository в проекте отсутствует - интерфейс определяете вы сами)
//
// Покройте тестами минимум:
//   - RegisterUser: успех, повторная регистрация
//   - LoginUser: успех, неверный пароль, несуществующий пользователь
//   - CreateOrder: успех, неверный номер Луна, повторная загрузка тем же пользователем, другим пользователем
//   - Withdraw: успех, нехватка баллов, неверный номер Луна
import (
	"context"
	"sync"
	"testing"
	"time"

	"gopherledger/internal/domain"
	"gopherledger/internal/stats"
)

type fakeRepo struct {
	mu           sync.Mutex
	nextID       int64
	users        map[int64]*domain.User
	usersByLogin map[string]*domain.User
	orders       map[string]*domain.Order
	balances     map[int64]*domain.Balance
	withdrawals  map[int64][]*domain.Withdrawal
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		nextID:       1,
		users:        make(map[int64]*domain.User),
		usersByLogin: make(map[string]*domain.User),
		orders:       make(map[string]*domain.Order),
		balances:     make(map[int64]*domain.Balance),
		withdrawals:  make(map[int64][]*domain.Withdrawal),
	}
}

func copyUser(u *domain.User) *domain.User {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

func copyOrder(o *domain.Order) *domain.Order {
	if o == nil {
		return nil
	}
	c := *o
	return &c
}

func (f *fakeRepo) CreateUser(login, passwordHash string) (*domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.usersByLogin[login]; ok {
		return nil, domain.ErrUserExists
	}
	u := &domain.User{ID: f.nextID, Login: login, PasswordHash: passwordHash}
	f.nextID++
	f.users[u.ID] = u
	f.usersByLogin[login] = u
	f.balances[u.ID] = &domain.Balance{}
	return copyUser(u), nil
}

func (f *fakeRepo) GetUserByLogin(login string) (*domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.usersByLogin[login]
	if !ok {
		return nil, domain.ErrUserNotFound
	}
	return copyUser(u), nil
}

func (f *fakeRepo) CreateOrder(userID int64, number string) (*domain.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if existing, ok := f.orders[number]; ok {
		if existing.UserID == userID {
			return nil, domain.ErrOrderOwnedByUser
		}
		return nil, domain.ErrOrderExists
	}
	o := &domain.Order{ID: f.nextID, UserID: userID, Number: number, Status: domain.OrderStatusNew, UploadedAt: time.Now().UTC()}
	f.nextID++
	f.orders[number] = o
	return copyOrder(o), nil
}

func (f *fakeRepo) GetUserOrders(userID int64) ([]domain.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.Order
	for _, o := range f.orders {
		if o.UserID == userID {
			out = append(out, *copyOrder(o))
		}
	}
	return out, nil
}

func (f *fakeRepo) GetOrdersForProcessing() ([]domain.Order, error) { return nil, nil }

func (f *fakeRepo) UpdateOrderStatus(number, status string, accrual float64) error { return nil }

func (f *fakeRepo) GetBalance(userID int64) (domain.Balance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.users[userID]; !ok {
		return domain.Balance{}, domain.ErrUserNotFound
	}
	return *f.balances[userID], nil
}

func (f *fakeRepo) Withdraw(userID int64, orderNumber string, sum float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	bal := f.balances[userID]
	if bal.Current < sum {
		return domain.ErrInsufficientFunds
	}
	bal.Current -= sum
	bal.Withdrawn += sum
	f.withdrawals[userID] = append(f.withdrawals[userID], &domain.Withdrawal{UserID: userID, OrderNumber: orderNumber, Sum: sum, ProcessedAt: time.Now().UTC()})
	return nil
}

func (f *fakeRepo) GetWithdrawals(userID int64) ([]domain.Withdrawal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := f.withdrawals[userID]
	out := make([]domain.Withdrawal, 0, len(items))
	for i := len(items) - 1; i >= 0; i-- {
		out = append(out, *items[i])
	}
	return out, nil
}

func (f *fakeRepo) Stats() (stats.Stats, error) { return stats.Stats{}, nil }

func TestRegisterUser(t *testing.T) {
	repo := newFakeRepo()
	s := New(repo)
	token, err := s.RegisterUser("alice", "secret")
	if err != nil || token == "" {
		t.Fatalf("unexpected: %v %q", err, token)
	}
	if repo.usersByLogin["alice"].PasswordHash == "secret" {
		t.Fatal("password not hashed")
	}
	if _, err := s.RegisterUser("alice", "secret2"); err != domain.ErrUserExists {
		t.Fatalf("want duplicate, got %v", err)
	}
}

func TestLoginUser(t *testing.T) {
	repo := newFakeRepo()
	s := New(repo)
	if _, err := s.RegisterUser("alice", "secret"); err != nil {
		t.Fatal(err)
	}
	if tok, err := s.LoginUser("alice", "secret"); err != nil || tok == "" {
		t.Fatalf("login ok: %v %q", err, tok)
	}
	if _, err := s.LoginUser("alice", "bad"); err != domain.ErrInvalidPassword {
		t.Fatalf("want invalid password, got %v", err)
	}
	if _, err := s.LoginUser("bob", "secret"); err != domain.ErrUserNotFound {
		t.Fatalf("want not found, got %v", err)
	}
}

func TestCreateOrder(t *testing.T) {
	repo := newFakeRepo()
	s := New(repo)
	_, _ = s.RegisterUser("alice", "secret")
	_, _ = s.RegisterUser("bob", "secret")
	if _, err := s.CreateOrder(1, "79927398713"); err != nil {
		t.Fatalf("want success, got %v", err)
	}
	if _, err := s.CreateOrder(1, "123"); err != domain.ErrInvalidOrder {
		t.Fatalf("want invalid order, got %v", err)
	}
	if _, err := s.CreateOrder(1, "79927398713"); err != domain.ErrOrderOwnedByUser {
		t.Fatalf("want owned, got %v", err)
	}
	if _, err := s.CreateOrder(2, "79927398713"); err != domain.ErrOrderExists {
		t.Fatalf("want exists, got %v", err)
	}
}

func TestWithdraw(t *testing.T) {
	repo := newFakeRepo()
	s := New(repo)
	_, _ = s.RegisterUser("alice", "secret")
	repo.balances[1].Current = 100
	if err := s.Withdraw(1, "79927398713", 25); err != nil {
		t.Fatalf("want success, got %v", err)
	}
	if err := s.Withdraw(1, "123", 25); err != domain.ErrInvalidOrder {
		t.Fatalf("want invalid order, got %v", err)
	}
	if err := s.Withdraw(1, "79927398713", 1000); err != domain.ErrInsufficientFunds {
		t.Fatalf("want insufficient funds, got %v", err)
	}
}

func TestServiceThinMethodsAndWorker(t *testing.T) {
	repo := newFakeRepo()
	s := New(repo)
	_, _ = s.RegisterUser("alice", "secret")
	if _, err := s.GetBalance(1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetUserOrders(1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetWithdrawals(1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetStats(); err != nil {
		t.Fatal(err)
	}
	s.processAllPendingOrders(context.Background())
}

func TestValidateLuhn(t *testing.T) {
	if !validateLuhn("79927398713") {
		t.Fatal("expected valid luhn")
	}
	if validateLuhn("123") {
		t.Fatal("expected invalid luhn")
	}
}
