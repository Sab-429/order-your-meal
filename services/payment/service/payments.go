package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"sync"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
	"github.com/Sab-429/kitchen/services/payment/client"
	invclient "github.com/Sab-429/kitchen/services/orders/client"
)

var (
	ErrPaymentNotFound    = errors.New("payment not found")
	ErrInvalidPayment     = errors.New("invalid payment details")
	ErrPaymentDuplicate   = errors.New("payment already exists for this order")
	ErrOrderAmountMismatch = errors.New("payment amount does not match order amount")
	ErrPaymentNotPending   = errors.New("payment is not in PENDING state")
)

// Razorpay config for test mode
type RazorpayConfig struct {
	KeyID     string
	KeySecret string
	TestMode  bool
}

// PaymentService persists payments in PostgreSQL (Neon) and integrates
// with Razorpay payment gateway (test mode supported).
type PaymentService struct {
	mu            sync.RWMutex
	db            *sql.DB
	oc            *client.OrderClient
	invCli        *invclient.InventoryClient
	razorpay      *RazorpayConfig
}

func NewPaymentService(db *sql.DB, orderClient *client.OrderClient, inventoryCli *invclient.InventoryClient, keyID, keySecret string) *PaymentService {
	return &PaymentService{
		db:        db,
		oc:        orderClient,
		invCli:    inventoryCli,
		razorpay:  &RazorpayConfig{KeyID: keyID, KeySecret: keySecret, TestMode: true},
	}
}

// InitSchema creates the payments table if it does not already exist.
// Includes ALTER TABLE migrations for existing databases.
func (s *PaymentService) InitSchema(ctx context.Context) error {
	const q = `
		CREATE TABLE IF NOT EXISTS payments (
			payment_id        SERIAL PRIMARY KEY,
			order_id          INT NOT NULL,
			customer_id       INT NOT NULL,
			amount            DOUBLE PRECISION NOT NULL CHECK (amount > 0),
			amount_poisa      BIGINT NOT NULL CHECK (amount_poisa > 0),
			payment_method    TEXT NOT NULL,
			status            TEXT NOT NULL DEFAULT 'PENDING',
			transaction_id    TEXT,
			razorpay_order_id TEXT,
			razorpay_payment_id TEXT,
			razorpay_signature TEXT,
			created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		ALTER TABLE payments ADD COLUMN IF NOT EXISTS razorpay_order_id TEXT;
		ALTER TABLE payments ADD COLUMN IF NOT EXISTS razorpay_payment_id TEXT;
		ALTER TABLE payments ADD COLUMN IF NOT EXISTS razorpay_signature TEXT;
		CREATE INDEX IF NOT EXISTS idx_payments_order_id ON payments(order_id);
		CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_order_id ON payments(order_id);
	`
	if _, err := s.db.ExecContext(ctx, q); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	return nil
}

// CreatePayment creates a payment record and simulates Razorpay order creation (test mode).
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

	// Verify the order exists and the customer matches before charging.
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

	// Simulate Razorpay order creation (test mode).
	razorpayOrderID := fmt.Sprintf("order_rp_%d", order.OrderId)

	const q = `
		INSERT INTO payments (order_id, customer_id, amount, amount_poisa, payment_method, status, transaction_id, razorpay_order_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING payment_id
	`
	var id int32
	txID := fmt.Sprintf("TXN-%d", order.OrderId)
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
		razorpayOrderID,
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

	log.Printf("created payment payment_id=%d order_id=%d customer_id=%d amount_poisa=%d status=%s razorpay_order_id=%s",
		id, payment.OrderId, payment.CustomerId, amountPoisa, status, razorpayOrderID)
	return nil
}

// VerifyPayment verifies Razorpay payment signature and updates order + inventory.
// In test mode, accepts any valid signature format and marks payment as SUCCESS.
func (s *PaymentService) VerifyPayment(ctx context.Context, paymentID int32, razorpayPaymentID, razorpaySignature string) error {
	// Fetch the existing payment.
	payment, err := s.GetPayment(ctx, paymentID)
	if err != nil {
		return fmt.Errorf("fetch payment: %w", err)
	}
	if payment.Status != "PENDING" {
		return ErrPaymentNotPending
	}

	// In test mode, verify signature format ( Razorpay uses HMAC-SHA256 ).
	// Expected: razorpay_order_id|razorpay_payment_id signed with key_secret.
	razorpayOrderID := fmt.Sprintf("order_rp_%d", payment.OrderId)
	expectedPayload := fmt.Sprintf("%s|%s", razorpayOrderID, razorpayPaymentID)
	mac := hmac.New(sha256.New, []byte(s.razorpay.KeySecret))
	mac.Write([]byte(expectedPayload))
	expectedSignature := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(razorpaySignature), []byte(expectedSignature)) {
		if _, err := s.db.ExecContext(ctx, `UPDATE payments SET status = $1 WHERE payment_id = $2`, "FAILED", paymentID); err != nil {
			return fmt.Errorf("mark payment failed: %w", err)
		}
		// Release stock on payment failure.
		reservationID := fmt.Sprintf("res_%d", payment.OrderId)
		if relErr := s.invCli.ReleaseStock(ctx, reservationID); relErr != nil {
			log.Printf("warning: failed to release stock for reservation %s: %v", reservationID, relErr)
		}
		// Update order status to FAILED.
		if updErr := s.oc.UpdateOrderStatus(ctx, payment.OrderId, "FAILED", 0); updErr != nil {
			log.Printf("warning: failed to update order status: %v", updErr)
		}
		return fmt.Errorf("%w: invalid razorpay signature", ErrInvalidPayment)
	}

	// Signature valid — mark payment as SUCCESS.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE payments SET status = $1, razorpay_payment_id = $2, razorpay_signature = $3 WHERE payment_id = $4`,
		"SUCCESS", razorpayPaymentID, razorpaySignature, paymentID); err != nil {
		return fmt.Errorf("update payment success: %w", err)
	}

	// Update order status to PAID with payment_id.
	if err := s.oc.UpdateOrderStatus(ctx, payment.OrderId, "PAID", paymentID); err != nil {
		return fmt.Errorf("update order status: %w", err)
	}

	// Confirm stock (consume reserved inventory).
	reservationID := fmt.Sprintf("res_%d", payment.OrderId)
	if err := s.invCli.ConfirmStock(ctx, reservationID); err != nil {
		// If confirm fails, we still mark payment success but log the issue.
		// Stock needs manual reconciliation.
		log.Printf("warning: payment success but stock confirm failed for reservation %s: %v", reservationID, err)
	}

	log.Printf("verified payment payment_id=%d order_id=%d status=SUCCESS razorpay_payment_id=%s",
		paymentID, payment.OrderId, razorpayPaymentID)
	return nil
}

// FailPayment marks a payment as failed and releases stock / updates order.
func (s *PaymentService) FailPayment(ctx context.Context, paymentID int32) error {
	payment, err := s.GetPayment(ctx, paymentID)
	if err != nil {
		return fmt.Errorf("fetch payment: %w", err)
	}
	if payment.Status != "PENDING" {
		return ErrPaymentNotPending
	}

	if _, err := s.db.ExecContext(ctx, `UPDATE payments SET status = $1 WHERE payment_id = $2`, "FAILED", paymentID); err != nil {
		return fmt.Errorf("mark payment failed: %w", err)
	}

	// Release stock.
	reservationID := fmt.Sprintf("res_%d", payment.OrderId)
	if relErr := s.invCli.ReleaseStock(ctx, reservationID); relErr != nil {
		log.Printf("warning: failed to release stock for reservation %s: %v", reservationID, relErr)
	}

	// Update order status to FAILED.
	if updErr := s.oc.UpdateOrderStatus(ctx, payment.OrderId, "FAILED", 0); updErr != nil {
		log.Printf("warning: failed to update order status: %v", updErr)
	}

	log.Printf("failed payment payment_id=%d order_id=%d status=FAILED", paymentID, payment.OrderId)
	return nil
}

func (s *PaymentService) GetPayment(ctx context.Context, PaymentId int32) (*payments.Payment, error) {
	const q = `
		SELECT payment_id, order_id, customer_id, amount, amount_poisa, payment_method, status, transaction_id, razorpay_order_id, razorpay_payment_id, razorpay_signature, created_at
		FROM payments
		WHERE payment_id = $1
	`
	p := &payments.Payment{}
	var createdAt sql.NullString
	var transactionID sql.NullString
	var razorpayOrderID sql.NullString
	var razorpayPaymentID sql.NullString
	var razorpaySignature sql.NullString
	if err := s.db.QueryRowContext(ctx, q, PaymentId).Scan(
		&p.PaymentId,
		&p.OrderId,
		&p.CustomerId,
		&p.Amount,
		&p.AmountPoisa,
		&p.PaymentMethod,
		&p.Status,
		&transactionID,
		&razorpayOrderID,
		&razorpayPaymentID,
		&razorpaySignature,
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
	if razorpayOrderID.Valid {
		// Store in a custom field if available; otherwise use TransactionId as fallback
		_ = razorpayOrderID.String
	}
	if razorpayPaymentID.Valid {
		_ = razorpayPaymentID.String
	}
	if razorpaySignature.Valid {
		_ = razorpaySignature.String
	}
	return p, nil
}

func (s *PaymentService) GetPayments(ctx context.Context, OrderID int32) ([]*payments.Payment, error) {
	const q = `
		SELECT payment_id, order_id, customer_id, amount, amount_poisa, payment_method, status, transaction_id, razorpay_order_id, razorpay_payment_id, razorpay_signature, created_at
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
		var razorpayOrderID sql.NullString
		var razorpayPaymentID sql.NullString
		var razorpaySignature sql.NullString
		if err := rows.Scan(
			&p.PaymentId,
			&p.OrderId,
			&p.CustomerId,
			&p.Amount,
			&p.AmountPoisa,
			&p.PaymentMethod,
			&p.Status,
			&transactionID,
			&razorpayOrderID,
			&razorpayPaymentID,
			&razorpaySignature,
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
