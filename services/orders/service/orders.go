package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
)

// OrderService persists orders in a PostgreSQL database (e.g. Neon).
type OrderService struct {
	mu   sync.RWMutex
	db   *sql.DB
	stmt map[string]*sql.Stmt
}

var (
	ErrOrderNotFound = errors.New("order not found")
)

func NewOrderService(db *sql.DB) *OrderService {
	return &OrderService{db: db}
}

// InitSchema creates the orders table if it does not already exist.
func (s *OrderService) InitSchema(ctx context.Context) error {
	const q = `
		CREATE TABLE IF NOT EXISTS orders (
			order_id     SERIAL PRIMARY KEY,
			customer_id  INT NOT NULL,
			product_id   INT NOT NULL,
			quantity     INT NOT NULL CHECK (quantity > 0),
			status       TEXT NOT NULL DEFAULT 'PENDING',
			amount_poisa BIGINT NOT NULL DEFAULT 0,
			payment_id   INT,
			created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_orders_customer_id ON orders(customer_id);
	`
	if _, err := s.db.ExecContext(ctx, q); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	return nil
}

func (s *OrderService) CreateOrder(ctx context.Context, order *orders.Order) error {
	if order == nil {
		return errors.New("order cannot be nil")
	}
	if order.CustomerId <= 0 {
		return errors.New("customer_id is required")
	}
	if order.ProductId <= 0 {
		return errors.New("product_id is required")
	}
	if order.Quantity <= 0 {
		return errors.New("quantity must be positive")
	}

	const q = `
		INSERT INTO orders (customer_id, product_id, quantity, status, amount_poisa, payment_id)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING order_id
	`
	var id int32
	if err := s.db.QueryRowContext(
		ctx,
		q,
		order.CustomerId,
		order.ProductId,
		order.Quantity,
		order.Status,
		order.AmountPoisa,
		order.PaymentId,
	).Scan(&id); err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	order.OrderId = id
	log.Printf("created order order_id=%d customer_id=%d product_id=%d quantity=%d", id, order.CustomerId, order.ProductId, order.Quantity)
	return nil
}

func (s *OrderService) GetOrder(ctx context.Context, OrderID int32) (*orders.Order, error) {
	const q = `
		SELECT order_id, customer_id, product_id, quantity, status, amount_poisa, payment_id, created_at
		FROM orders
		WHERE order_id = $1
	`
	o := &orders.Order{}
	var createdAt sql.NullString
	if err := s.db.QueryRowContext(ctx, q, OrderID).Scan(
		&o.OrderId,
		&o.CustomerId,
		&o.ProductId,
		&o.Quantity,
		&o.Status,
		&o.AmountPoisa,
		&o.PaymentId,
		&createdAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrOrderNotFound
		}
		return nil, fmt.Errorf("get order: %w", err)
	}
	return o, nil
}

func (s *OrderService) GetOrders(ctx context.Context, CustomerID int32) ([]*orders.Order, error) {
	const q = `
		SELECT order_id, customer_id, product_id, quantity, status, amount_poisa, payment_id, created_at
		FROM orders
		WHERE customer_id = $1
		ORDER BY order_id DESC
	`
	rows, err := s.db.QueryContext(ctx, q, CustomerID)
	if err != nil {
		return nil, fmt.Errorf("get orders: %w", err)
	}
	defer rows.Close()

	var result []*orders.Order
	for rows.Next() {
		o := &orders.Order{}
		var createdAt sql.NullString
		if err := rows.Scan(
			&o.OrderId,
			&o.CustomerId,
			&o.ProductId,
			&o.Quantity,
			&o.Status,
			&o.AmountPoisa,
			&o.PaymentId,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan order: %w", err)
		}
		result = append(result, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate orders: %w", err)
	}
	if result == nil {
		result = []*orders.Order{}
	}
	return result, nil
}

// Close releases database resources.
func (s *OrderService) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}
