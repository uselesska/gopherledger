// Пакет store реализует хранилище данных в памяти.
// Используйте отдельные мьютексы для независимых групп данных.
// Реализуйте этот пакет самостоятельно.
package store

import (
	"gopherledger/internal/domain"
	"gopherledger/internal/stats"
	"sort"
	"sync"
	"time"
)

// Store хранит все данные приложения в памяти.
// Добавьте средства защиты конкурентного доступа самостоятельно.
type Store struct {
	mu sync.RWMutex
	// users хранит пользователей по их ID
	users map[int64]*domain.User

	// usersByLogin хранит пользователей по логину - для быстрого поиска при авторизации
	usersByLogin map[string]*domain.User

	// orders хранит заказы по номеру заказа
	orders map[string]*domain.Order

	// balances хранит текущий баланс каждого пользователя по его ID
	balances map[int64]*domain.Balance

	// withdrawals хранит историю списаний для каждого пользователя по его ID
	withdrawals map[int64][]*domain.Withdrawal

	// nextID используется для генерации уникальных числовых ID
	nextID int64
}

// New создаёт и возвращает новое пустое хранилище.
func New() *Store {
	return &Store{
		users:        make(map[int64]*domain.User),
		usersByLogin: make(map[string]*domain.User),
		orders:       make(map[string]*domain.Order),
		balances:     make(map[int64]*domain.Balance),
		withdrawals:  make(map[int64][]*domain.Withdrawal),
		nextID:       1,
	}
}

func (s *Store) next() int64 {
	id := s.nextID
	s.nextID++
	return id
}

// CreateUser добавляет нового пользователя.
// Возвращает domain.ErrUserExists если логин уже занят.
func (s *Store) CreateUser(login, passwordHash string) (*domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.usersByLogin[login]; ok {
		return nil, domain.ErrUserExists
	}

	user := &domain.User{
		ID:           s.next(),
		Login:        login,
		PasswordHash: passwordHash,
	}
	s.users[user.ID] = user
	s.usersByLogin[login] = user
	s.balances[user.ID] = &domain.Balance{}
	return cloneUser(user), nil
}

// GetUserByLogin возвращает пользователя по логину.
// Возвращает domain.ErrUserNotFound если пользователь не найден.
func (s *Store) GetUserByLogin(login string) (*domain.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	user, ok := s.usersByLogin[login]
	if !ok {
		return nil, domain.ErrUserNotFound
	}
	return cloneUser(user), nil
}

// CreateOrder добавляет новый заказ для пользователя.
// Возвращает domain.ErrOrderOwnedByUser если этот пользователь уже загружал этот номер.
// Возвращает domain.ErrOrderExists если номер принадлежит другому пользователю.
func (s *Store) CreateOrder(userID int64, number string) (*domain.Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.orders[number]; ok {
		if existing.UserID == userID {
			return nil, domain.ErrOrderOwnedByUser
		}
		return nil, domain.ErrOrderExists
	}

	order := &domain.Order{
		ID:         s.next(),
		UserID:     userID,
		Number:     number,
		Status:     domain.OrderStatusNew,
		UploadedAt: time.Now().UTC(),
	}
	s.orders[number] = order
	return cloneOrder(order), nil
}

// GetUserOrders возвращает все заказы пользователя, сначала новые.
func (s *Store) GetUserOrders(userID int64) ([]domain.Order, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]domain.Order, 0)
	for _, order := range s.orders {
		if order.UserID == userID {
			out = append(out, *cloneOrder(order))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UploadedAt.After(out[j].UploadedAt)
	})
	return out, nil
}

// GetOrdersForProcessing возвращает все заказы в статусе NEW или PROCESSING.
func (s *Store) GetOrdersForProcessing() ([]domain.Order, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]domain.Order, 0)
	for _, order := range s.orders {
		if order.Status == domain.OrderStatusNew || order.Status == domain.OrderStatusProcessing {
			out = append(out, *cloneOrder(order))
		}
	}
	return out, nil
}

// UpdateOrderStatus обновляет статус и начисление заказа.
// Если статус PROCESSED и accrual > 0, баланс пользователя пополняется.
func (s *Store) UpdateOrderStatus(number, status string, accrual float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	order, ok := s.orders[number]
	if !ok {
		return domain.ErrInvalidOrder
	}
	order.Status = status
	order.Accrual = accrual
	if status == domain.OrderStatusProcessed && accrual > 0 {
		if bal, ok := s.balances[order.UserID]; ok {
			bal.Current += accrual
		}
	}
	return nil
}

// GetBalance возвращает баланс пользователя.
func (s *Store) GetBalance(userID int64) (domain.Balance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if _, ok := s.users[userID]; !ok {
		return domain.Balance{}, domain.ErrUserNotFound
	}
	bal, ok := s.balances[userID]
	if !ok {
		return domain.Balance{}, nil
	}
	return *bal, nil
}

// Withdraw списывает сумму с баланса и записывает операцию.
// Возвращает domain.ErrInsufficientFunds если баланса не хватает.
// Обе операции должны быть атомарны: либо обе успешны, либо ни одна.
func (s *Store) Withdraw(userID int64, orderNumber string, sum float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.users[userID]; !ok {
		return domain.ErrUserNotFound
	}
	bal, ok := s.balances[userID]
	if !ok {
		bal = &domain.Balance{}
		s.balances[userID] = bal
	}
	if bal.Current < sum {
		return domain.ErrInsufficientFunds
	}
	bal.Current -= sum
	bal.Withdrawn += sum
	s.withdrawals[userID] = append(s.withdrawals[userID], &domain.Withdrawal{
		ID:          s.next(),
		UserID:      userID,
		OrderNumber: orderNumber,
		Sum:         sum,
		ProcessedAt: time.Now().UTC(),
	})
	return nil
}

// GetWithdrawals возвращает историю списаний пользователя, сначала новые.
func (s *Store) GetWithdrawals(userID int64) ([]domain.Withdrawal, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if _, ok := s.users[userID]; !ok {
		return nil, domain.ErrUserNotFound
	}
	items := s.withdrawals[userID]
	out := make([]domain.Withdrawal, 0, len(items))
	for i := len(items) - 1; i >= 0; i-- {
		out = append(out, *items[i])
	}
	return out, nil
}

// вспомогательный функции
func (s *Store) Stats() (stats.Stats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := stats.Stats{Users: len(s.users), GeneratedAt: time.Now().UTC()}
	for _, order := range s.orders {
		st.OrdersTotal++
		switch order.Status {
		case domain.OrderStatusNew:
			st.OrdersNew++
		case domain.OrderStatusProcessing:
			st.OrdersProcessing++
		case domain.OrderStatusInvalid:
			st.OrdersInvalid++
		case domain.OrderStatusProcessed:
			st.OrdersProcessed++
			st.TotalAccrual += order.Accrual
		}
	}
	for _, bal := range s.balances {
		st.TotalWithdrawn += bal.Withdrawn
	}
	return st, nil
}

func cloneUser(u *domain.User) *domain.User {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

func cloneOrder(o *domain.Order) *domain.Order {
	if o == nil {
		return nil
	}
	c := *o
	return &c
}
