package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
	"github.com/Sab-429/kitchen/services/orders/client"
)

var (
	ErrOrderNotFound = errors.New("order not found")
)

// OrderService persists orders in a PostgreSQL database (e.g. Neon).
type OrderService struct {
	mu           sync.RWMutex
	db           *sql.DB
	inventoryCli *client.InventoryClient
}

func NewOrderService(db *sql.DB, inventoryCli *client.InventoryClient) *OrderService {
	return &OrderService{db: db, inventoryCli: inventoryCli}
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
		CREATE INDEX IF NOT EXISTS idx_orders_status ON orders(status);
		CREATE INDEX IF NOT EXISTS idx_orders_payment_id ON orders(payment_id);
	`
	if _, err := s.db.ExecContext(ctx, q); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	return nil
}

// CreateOrder creates an order with auto-calculated amount (quantity * product price)
// and reserves stock atomically. Order starts in PENDING state.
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

	// Auto-calculate amount from product price
	pricePoisa, err := s.inventoryCli.GetProductPrice(ctx, int64(order.ProductId))
	if err != nil {
		return fmt.Errorf("failed to get product price: %w", err)
	}
	if pricePoisa <= 0 {
		return fmt.Errorf("product %d has no price configured", order.ProductId)
	}

	amountPoisa := int64(order.Quantity) * pricePoisa

	// Default status to PENDING
	order.Status = "PENDING"
	order.AmountPoisa = amountPoisa

	// Insert order first to get order_id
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

	// Reserve stock for this order
	reservationID := fmt.Sprintf("res_%d", order.OrderId)
	items := map[int64]int64{
		int64(order.ProductId): int64(order.Quantity),
	}
	if err := s.inventoryCli.ReserveStock(ctx, reservationID, int64(order.OrderId), items); err != nil {
		// Stock reservation failed — mark order as FAILED
		_, updateErr := s.db.ExecContext(ctx, `UPDATE orders SET status = $1 WHERE order_id = $2`, "FAILED", order.OrderId)
		if updateErr != nil {
			log.Printf("failed to update order status to FAILED after stock reservation error: %v", updateErr)
		}
		return fmt.Errorf("stock reservation failed: %w", err)
	}

	log.Printf("created order order_id=%d customer_id=%d product_id=%d quantity=%d amount_poisa=%d status=PENDING stock_reserved=%s",
		id, order.CustomerId, order.ProductId, order.Quantity, amountPoisa, reservationID)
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

// UpdateOrderStatus updates the order status and optional payment_id.
func (s *OrderService) UpdateOrderStatus(ctx context.Context, orderID int32, status string, paymentID int32) error {
	const q = `
		UPDATE orders
		SET status = $1, payment_id = $2
		WHERE order_id = $3
	`
	result, err := s.db.ExecContext(ctx, q, status, paymentID, orderID)
	if err != nil {
		return fmt.Errorf("update order status: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return ErrOrderNotFound
	}
	log.Printf("updated order order_id=%d status=%s payment_id=%d", orderID, status, paymentID)
	return nil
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
