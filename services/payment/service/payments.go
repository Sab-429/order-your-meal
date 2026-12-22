package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
	"github.com/Sab-429/kitchen/services/payment/client"
)

var (
	ErrPaymentNotFound    = errors.New("payment not found")
	ErrInvalidPayment     = errors.New("invalid payment details")
	ErrPaymentDuplicate   = errors.New("payment already exists for this order")
	ErrOrderAmountMismatch = errors.New("payment amount does not match order amount")
)

// PaymentService persists payments in PostgreSQL (Neon) and enforces
// business-logic guards around amount verification and idempotency.
type PaymentService struct {
	mu   sync.RWMutex
	db   *sql.DB
	oc   *client.OrderClient
}

func NewPaymentService(db *sql.DB, orderClient *client.OrderClient) *PaymentService {
	return &PaymentService{db: db, oc: orderClient}
}

// InitSchema creates the payments table if it does not already exist.
func (s *PaymentService) InitSchema(ctx context.Context) error {
	const q = `
		CREATE TABLE IF NOT EXISTS payments (
			payment_id      SERIAL PRIMARY KEY,
			order_id        INT NOT NULL,
			customer_id     INT NOT NULL,
			amount          DOUBLE PRECISION NOT NULL CHECK (amount > 0),
			amount_poisa    BIGINT NOT NULL CHECK (amount_poisa > 0),
			payment_method  TEXT NOT NULL,
			status          TEXT NOT NULL DEFAULT 'PENDING',
			transaction_id  TEXT,
			created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_payments_order_id ON payments(order_id);
		CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_order_id ON payments(order_id);
	`
	if _, err := s.db.ExecContext(ctx, q); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	return nil
}

func (s *PaymentService) CreatePayment(ctx context.Context, payment *payments.Payment) error {
	if payment == nil {
		return errors.New("payment cannot be nil")
	}
	if payment.OrderId <= 0 {
		return ErrInvalidPayment
	}
	if payment.CustomerId <= 0 {
		return ErrInvalidPayment
	}

	// L8 fix: verify the order exists and the customer matches before charging.
	order, err := s.oc.GetOrder(ctx, payment.OrderId)
	if err != nil {
		return fmt.Errorf("order lookup failed: %w", err)
	}
	if order.CustomerId != payment.CustomerId {
		return fmt.Errorf("%w: customer %d does not match order customer %d", ErrInvalidPayment, payment.CustomerId, order.CustomerId)
	}

	// Derive amount server-side from the order (amount_poisa is in minor units).
	amountPoisa := order.AmountPoisa
	if amountPoisa <= 0 {
		return fmt.Errorf("%w: order %d has no amount", ErrInvalidPayment, payment.OrderId)
	}
	amount := float64(amountPoisa) / 100.0

	// L6 fix: natural idempotency — one payment per order_id via unique index.
	const q = `
		INSERT INTO payments (order_id, customer_id, amount, amount_poisa, payment_method, status, transaction_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING payment_id
	`
	var id int32
	txID := fmt.Sprintf("TXN-%d", order.OrderId)
	// L3 fix: default to PENDING, never hardcode SUCCESS.
	status := "PENDING"

	if err := s.db.QueryRowContext(
		ctx,
		q,
		payment.OrderId,
		payment.CustomerId,
		amount,
		amountPoisa,
		payment.PaymentMethod,
		status,
		txID,
	).Scan(&id); err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: order_id=%d", ErrPaymentDuplicate, payment.OrderId)
		}
		return fmt.Errorf("create payment: %w", err)
	}
	payment.PaymentId = id
	payment.Amount = amount
	payment.AmountPoisa = amountPoisa
	payment.Status = status
	payment.TransactionId = txID

	log.Printf("created payment payment_id=%d order_id=%d customer_id=%d amount_poisa=%d status=%s",
		id, payment.OrderId, payment.CustomerId, amountPoisa, status)
	return nil
}

func (s *PaymentService) GetPayment(ctx context.Context, PaymentId int32) (*payments.Payment, error) {
	const q = `
		SELECT payment_id, order_id, customer_id, amount, amount_poisa, payment_method, status, transaction_id, created_at
		FROM payments
		WHERE payment_id = $1
	`
	p := &payments.Payment{}
	var createdAt sql.NullString
	var transactionID sql.NullString
	if err := s.db.QueryRowContext(ctx, q, PaymentId).Scan(
		&p.PaymentId,
		&p.OrderId,
		&p.CustomerId,
		&p.Amount,
		&p.AmountPoisa,
		&p.PaymentMethod,
		&p.Status,
		&transactionID,
		&createdAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPaymentNotFound
		}
		return nil, fmt.Errorf("get payment: %w", err)
	}
	if transactionID.Valid {
		p.TransactionId = transactionID.String
	}
	return p, nil
}

func (s *PaymentService) GetPayments(ctx context.Context, OrderID int32) ([]*payments.Payment, error) {
	const q = `
		SELECT payment_id, order_id, customer_id, amount, amount_poisa, payment_method, status, transaction_id, created_at
		FROM payments
		WHERE order_id = $1
		ORDER BY payment_id DESC
	`
	rows, err := s.db.QueryContext(ctx, q, OrderID)
	if err != nil {
		return nil, fmt.Errorf("get payments: %w", err)
	}
	defer rows.Close()

	var result []*payments.Payment
	for rows.Next() {
		p := &payments.Payment{}
		var createdAt sql.NullString
		var transactionID sql.NullString
		if err := rows.Scan(
			&p.PaymentId,
			&p.OrderId,
			&p.CustomerId,
			&p.Amount,
			&p.AmountPoisa,
			&p.PaymentMethod,
			&p.Status,
			&transactionID,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan payment: %w", err)
		}
		if transactionID.Valid {
			p.TransactionId = transactionID.String
		}
		result = append(result, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate payments: %w", err)
	}
	if result == nil {
		result = []*payments.Payment{}
	}
	return result, nil
}

// Close releases database resources.
func (s *PaymentService) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// isUniqueViolation detects PostgreSQL unique-violation errors (23505).
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	e, ok := err.(interface{ Code() string })
	return ok && e.Code() == "23505"
}
