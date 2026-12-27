package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
	invclient "github.com/Sab-429/kitchen/services/orders/client"
	"github.com/Sab-429/kitchen/services/orders/service"
	"github.com/Sab-429/kitchen/services/payment/client"
)

var (
	ErrPaymentNotFound     = errors.New("payment not found")
	ErrInvalidPayment      = errors.New("invalid payment details")
	ErrInvalidOrderID      = errors.New("invalid order_id")
	ErrPaymentDuplicate    = errors.New("payment already exists for this order")
	ErrOrderAmountMismatch = errors.New("payment amount does not match order amount")
	ErrPaymentNotPending   = errors.New("payment is not in PENDING state")
	ErrRazorpayAPI         = errors.New("razorpay API error")
)

// RazorpayConfig holds Razorpay API credentials.
type RazorpayConfig struct {
	KeyID     string
	KeySecret string
	BaseURL   string
}

// RazorpayOrderRequest matches Razorpay's create order API.
type RazorpayOrderRequest struct {
	Amount         int64             `json:"amount"`   // amount in paise
	Currency       string            `json:"currency"` // "INR"
	Receipt        string            `json:"receipt"`  // unique receipt id
	Notes          map[string]string `json:"notes,omitempty"`
	PaymentCapture int               `json:"payment_capture,omitempty"` // 1 = auto capture
}

// RazorpayOrderResponse matches Razorpay's create order response.
type RazorpayOrderResponse struct {
	ID         string            `json:"id"`
	Entity     string            `json:"entity"`
	Amount     int64             `json:"amount"`
	AmountPaid int64             `json:"amount_paid"`
	AmountDue  int64             `json:"amount_due"`
	Currency   string            `json:"currency"`
	Receipt    string            `json:"receipt"`
	OfferID    string            `json:"offer_id"`
	Status     string            `json:"status"`
	Attempts   int               `json:"attempts"`
	Notes      map[string]string `json:"notes"`
	CreatedAt  int64             `json:"created_at"`
}

// RazorpayPaymentResponse matches Razorpay's fetch payment response.
type RazorpayPaymentResponse struct {
	ID               string            `json:"id"`
	Entity           string            `json:"entity"`
	Amount           int64             `json:"amount"`
	Currency         string            `json:"currency"`
	Status           string            `json:"status"`
	OrderID          string            `json:"order_id"`
	InvoiceID        string            `json:"invoice_id"`
	International    bool              `json:"international"`
	Method           string            `json:"method"`
	AmountTransfered int64             `json:"amount_transfered"`
	Bank             string            `json:"bank"`
	Wallet           string            `json:"wallet"`
	Vpa              string            `json:"vpa"`
	PayerAccount     string            `json:"payer_account"`
	Contact          string            `json:"contact"`
	Notes            map[string]string `json:"notes"`
	Fee              int64             `json:"fee"`
	Tax              int64             `json:"tax"`
	ErrorCode        string            `json:"error_code"`
	ErrorDescription string            `json:"error_description"`
	ErrorSource      string            `json:"error_source"`
	ErrorStep        string            `json:"error_step"`
	ErrorReason      string            `json:"error_reason"`
	AcquirerData     map[string]string `json:"acquirer_data"`
	CreatedAt        int64             `json:"created_at"`
}

// PaymentService persists payments in PostgreSQL (Neon) and integrates
// with Razorpay payment gateway (test mode).
type PaymentService struct {
	mu         sync.RWMutex
	db         *sql.DB
	oc         *client.OrderClient
	invCli     *invclient.InventoryClient
	razorpay   *RazorpayConfig
	httpClient *http.Client
}

func NewPaymentService(db *sql.DB, orderClient *client.OrderClient, inventoryCli *invclient.InventoryClient, keyID, keySecret string) *PaymentService {
	return &PaymentService{
		db:         db,
		oc:         orderClient,
		invCli:     inventoryCli,
		razorpay:   &RazorpayConfig{KeyID: keyID, KeySecret: keySecret, BaseURL: "https://api.razorpay.com/v1"},
		httpClient: &http.Client{Timeout: 30 * time.Second},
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

// razorpayRequest makes an authenticated request to Razorpay API.
func (s *PaymentService) razorpayRequest(method, path string, body interface{}) ([]byte, error) {
	var reqBody []byte
	var err error
	if body != nil {
		reqBody, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
	}

	req, err := http.NewRequest(method, s.razorpay.BaseURL+path, bytes.NewReader(reqBody))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	// Razorpay uses Basic Auth with key_id:key_secret
	req.SetBasicAuth(s.razorpay.KeyID, s.razorpay.KeySecret)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("razorpay request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: status=%d body=%s", ErrRazorpayAPI, resp.StatusCode, string(respBody))
	}

	return respBody, nil
}

// CreatePayment creates a payment record and creates a real Razorpay order (test mode).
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
	//verify order exists or not before creating payment
	order, err := s.oc.GetOrder(ctx, payment.OrderId)
	if err != nil {
		if errors.Is(err, service.ErrOrderNotFound) {
			log.Printf("[PAYMENT] Invalid order_id attempted: order_id=%d", payment.OrderId)
			return ErrInvalidOrderID
		}
		return fmt.Errorf("order lookup failed: %w", err)
	}
	if order.CustomerId != payment.CustomerId {
		return fmt.Errorf("%w: customer %d does not match order customer %d", ErrInvalidPayment, payment.CustomerId, order.CustomerId)
	}
	if order.OrderId != payment.OrderId {
		return fmt.Errorf("%w: order %d does not match with customer order %d", ErrInvalidOrderID, payment.OrderId, order.OrderId)
	}

	// Derive amount server-side from the order (amount_poisa is in minor units).
	amountPoisa := order.AmountPoisa
	if amountPoisa <= 0 {
		return fmt.Errorf("%w: order %d has no amount", ErrInvalidPayment, payment.OrderId)
	}
	amount := float64(amountPoisa) / 100.0

	// Create real Razorpay order (test mode).
	razorpayOrderID := fmt.Sprintf("order_%d", payment.OrderId)
	razorpayRespBody, err := s.razorpayRequest("POST", "/orders", RazorpayOrderRequest{
		Amount:         amountPoisa,
		Currency:       "INR",
		Receipt:        razorpayOrderID,
		PaymentCapture: 1, // auto-capture
		Notes: map[string]string{
			"order_id":    fmt.Sprintf("%d", payment.OrderId),
			"customer_id": fmt.Sprintf("%d", payment.CustomerId),
		},
	})
	if err != nil {
		return fmt.Errorf("razorpay create order: %w", err)
	}

	var razorpayOrder RazorpayOrderResponse
	if err := json.Unmarshal(razorpayRespBody, &razorpayOrder); err != nil {
		return fmt.Errorf("parse razorpay order response: %w", err)
	}

	log.Printf("Razorpay order created: id=%s status=%s amount=%d", razorpayOrder.ID, razorpayOrder.Status, razorpayOrder.Amount)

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
		razorpayOrder.ID,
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
		id, payment.OrderId, payment.CustomerId, amountPoisa, status, razorpayOrder.ID)
	return nil
}

// VerifyPayment verifies Razorpay payment by fetching payment status from Razorpay API.
// On success: updates payment → SUCCESS, order → PAID, inventory → CONFIRMED.
// On failure: updates payment → FAILED, order → FAILED, inventory → RELEASED.
func (s *PaymentService) VerifyPayment(ctx context.Context, paymentID int32, razorpayPaymentID, razorpaySignature string) error {
	// Fetch the existing payment.
	payment, err := s.GetPayment(ctx, paymentID)
	if err != nil {
		return fmt.Errorf("fetch payment: %w", err)
	}
	if payment.Status != "PENDING" {
		return ErrPaymentNotPending
	}

	// Option 1: Verify Razorpay signature locally (HMAC-SHA256).
	// Look up the stored razorpay_order_id from the database (created by Razorpay API in CreatePayment).
	var storedRazorpayOrderID string
	if err := s.db.QueryRowContext(ctx,
		`SELECT razorpay_order_id FROM payments WHERE payment_id = $1`,
		paymentID,
	).Scan(&storedRazorpayOrderID); err != nil {
		return fmt.Errorf("fetch razorpay order id: %w", err)
	}

	expectedPayload := fmt.Sprintf("%s|%s", storedRazorpayOrderID, razorpayPaymentID)
	mac := hmac.New(sha256.New, []byte(s.razorpay.KeySecret))
	mac.Write([]byte(expectedPayload))
	expectedSignature := hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(razorpaySignature), []byte(expectedSignature)) {
		// Mark payment as failed on signature mismatch.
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

	// Option 2: Verify payment status with Razorpay API (real verification).
	paymentRespBody, err := s.razorpayRequest("GET", fmt.Sprintf("/payments/%s", razorpayPaymentID), nil)
	if err != nil {
		return fmt.Errorf("razorpay fetch payment: %w", err)
	}

	var razorpayPayment RazorpayPaymentResponse
	if err := json.Unmarshal(paymentRespBody, &razorpayPayment); err != nil {
		return fmt.Errorf("parse razorpay payment response: %w", err)
	}

	log.Printf("Razorpay payment fetch: id=%s status=%s order_id=%s amount=%d",
		razorpayPayment.ID, razorpayPayment.Status, razorpayPayment.OrderID, razorpayPayment.Amount)

	//Critical issue - Businesslogic - verify Razorpay payment amount matches our stored order amount
	//major flaw := Trusting client-provided amounts(my ex) - Always trust server strored amount(my love, love u bbyyy)

	if razorpayPayment.Amount != payment.AmountPoisa {
		log.Printf("[PAYMENT] Amount mismatch: order_id=%d stored_amount=%d razorpay_amount=%d",
			payment.OrderId, payment.AmountPoisa, razorpayPayment.Amount)

		// Mark payment as failed due to amount mismatch.
		if _, err := s.db.ExecContext(ctx, `UPDATE payments SET status = $1 WHERE payment_id = $2`, "FAILED", paymentID); err != nil {
			return fmt.Errorf("mark payment failed: %w", err)
		}

		//Release stock for amount mismatch

		reservationID := fmt.Sprintf("res_%d", payment.OrderId)
		if relErr := s.invCli.ReleaseStock(ctx, reservationID); relErr != nil {
			log.Printf("warning: failed to release stock for reservation %s: %v", reservationID, relErr)
		}
		// Update order status to FAILED.
		if updErr := s.oc.UpdateOrderStatus(ctx, payment.OrderId, "FAILED", 0); updErr != nil {
			log.Printf("warning: failed to update order status: %v", updErr)
		}
		return fmt.Errorf("%w: stored=%d razorpay=%d", ErrOrderAmountMismatch, payment.AmountPoisa, razorpayPayment.Amount)
	}
	// CRITICAL: Verify Razorpay order_id matches our stored razorpay_order_id.

	if razorpayPayment.OrderID != storedRazorpayOrderID {
		log.Printf("[PAYMENT] Order ID mismatch: payment_id=%d stored_order=%s razorpay_order=%s",
			paymentID, storedRazorpayOrderID, razorpayPayment.OrderID)
		if _, err := s.db.ExecContext(ctx, `UPDATE payments SET status = $1 WHERE payment_id = $2`, "FAILED", paymentID); err != nil {
			return fmt.Errorf("mark payment failed: %w", err)
		}
		//Release stock for amount mismatch

		reservationID := fmt.Sprintf("res_%d", payment.OrderId)
		if relErr := s.invCli.ReleaseStock(ctx, reservationID); relErr != nil {
			log.Printf("warning: failed to release stock for reservation %s: %v", reservationID, relErr)
		}
		if updErr := s.oc.UpdateOrderStatus(ctx, payment.OrderId, "FAILED", 0); updErr != nil {
			log.Printf("warning: failed to update order status: %v", updErr)
		}

		return fmt.Errorf("%w: stored=%s razorpay=%s", ErrInvalidOrderID, storedRazorpayOrderID, razorpayPayment.OrderID)
	}
	// // Determine final status based on Razorpay response.
	finalStatus := "FAILED"
	if razorpayPayment.Status == "captured" || razorpayPayment.Status == "authorized" {
		finalStatus = "SUCCESS"
	}
	// Update payment status.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE payments SET status = $1, razorpay_payment_id = $2, razorpay_signature = $3 WHERE payment_id = $4`,
		finalStatus, razorpayPaymentID, razorpaySignature, paymentID); err != nil {
		return fmt.Errorf("update payment status: %w", err)
	}

	if finalStatus == "SUCCESS" {
		// Update order status to PAID with payment_id.
		if err := s.oc.UpdateOrderStatus(ctx, payment.OrderId, "PAID", paymentID); err != nil {
			return fmt.Errorf("update order status: %w", err)
		}

		// Confirm stock (consume reserved inventory).
		reservationID := fmt.Sprintf("res_%d", payment.OrderId)
		if err := s.invCli.ConfirmStock(ctx, reservationID); err != nil {
			// If confirm fails, we still mark payment success but log the issue.
			log.Printf("warning: payment success but stock confirm failed for reservation %s: %v", reservationID, err)
		}

		log.Printf("verified payment payment_id=%d order_id=%d status=SUCCESS razorpay_payment_id=%s",
			paymentID, payment.OrderId, razorpayPaymentID)
	} else {
		// Payment failed — release stock and update order.
		reservationID := fmt.Sprintf("res_%d", payment.OrderId)
		if relErr := s.invCli.ReleaseStock(ctx, reservationID); relErr != nil {
			log.Printf("warning: failed to release stock for reservation %s: %v", reservationID, relErr)
		}
		if updErr := s.oc.UpdateOrderStatus(ctx, payment.OrderId, "FAILED", 0); updErr != nil {
			log.Printf("warning: failed to update order status: %v", updErr)
		}

		log.Printf("failed payment payment_id=%d order_id=%d status=FAILED razorpay_payment_id=%s",
			paymentID, payment.OrderId, razorpayPaymentID)
	}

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
