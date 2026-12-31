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
	"net/url"
	"strings"
	"sync"
	"time"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
	invclient "github.com/Sab-429/kitchen/services/orders/client"
	"github.com/Sab-429/kitchen/services/payment/client"
	"github.com/Sab-429/kitchen/services/payment/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	StatusInitiated         = "INITIATED"
	StatusPending           = "PENDING"
	StatusAuthorized        = "AUTHORIZED"
	StatusSuccess           = "SUCCESS"
	StatusFailed            = "FAILED"
	StatusPartiallyRefunded = "PARTIALLY_REFUNDED"
	StatusRefunded          = "REFUNDED"

	RefundInitiated = "INITIATED"
	RefundProcessed = "PROCESSED"
	RefundFailed    = "FAILED"

	DefaultCurrency = "INR"
)

var (
	ErrPaymentNotFound      = errors.New("payment not found")
	ErrInvalidPayment       = errors.New("invalid payment details")
	ErrInvalidOrderID       = errors.New("invalid order_id")
	ErrInvalidOrderState    = errors.New("order is not payable in its current state")
	ErrPaymentDuplicate     = errors.New("active or completed payment already exists for this order")
	ErrIdempotencyConflict  = errors.New("idempotency key already used with different request")
	ErrOrderAmountMismatch  = errors.New("payment amount does not match order amount")
	ErrCurrencyMismatch     = errors.New("payment currency does not match expected currency")
	ErrPaymentNotPending    = errors.New("payment is not in a payable state")
	ErrUnauthorized         = errors.New("caller does not own this payment")
	ErrInvalidRefundAmount  = errors.New("refund amount exceeds remaining refundable balance")
	ErrPaymentNotRefundable = errors.New("payment is not refundable")
	ErrInvalidWebhookSig    = errors.New("invalid webhook signature")
	ErrRazorpayAPI          = errors.New("razorpay API error")
)

// RazorpayConfig holds Razorpay API credentials.
type RazorpayConfig struct {
	KeyID         string
	KeySecret     string
	WebhookSecret string
	BaseURL       string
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
	Amount     int64             `json:"amount"`
	AmountPaid int64             `json:"amount_paid"`
	AmountDue  int64             `json:"amount_due"`
	Currency   string            `json:"currency"`
	Receipt    string            `json:"receipt"`
	Status     string            `json:"status"`
	Notes      map[string]string `json:"notes"`
	CreatedAt  int64             `json:"created_at"`
}

type RazorpayOrdersListResponse struct {
	Items []RazorpayOrderResponse `json:"items"`
}

// RazorpayPaymentResponse matches Razorpay's fetch payment response.
type RazorpayPaymentResponse struct {
	ID               string `json:"id"`
	Amount           int64  `json:"amount"`
	AmountRefunded   int64  `json:"amount_refunded"`
	Currency         string `json:"currency"`
	Status           string `json:"status"`
	OrderID          string `json:"order_id"`
	Method           string `json:"method"`
	ErrorCode        string `json:"error_code"`
	ErrorDescription string `json:"error_description"`
	ErrorReason      string `json:"error_reason"`
	CreatedAt        int64  `json:"created_at"`
}
type RazorpayOrderPaymentsResponse struct {
	Items []RazorpayPaymentResponse `json:"items"`
}

type RazorpayRefundRequest struct {
	Amount int64             `json:"amount"`
	Notes  map[string]string `json:"notes,omitempty"`
}

type RazorpayRefundResponse struct {
	ID        string `json:"id"`
	PaymentID string `json:"payment_id"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
	Status    string `json:"status"`
	// pending, processed, failed
}

type webhookEnvelope struct {
	Event   string `json:"event"`
	Payload struct {
		Payment struct {
			Entity RazorpayPaymentResponse `json:"entity"`
		} `json:"payment"`
		Refund struct {
			Entity RazorpayRefundResponse `json:"entity"`
		} `json:"refund"`
	} `json:"payload"`
}

type outboxPayload struct {
	OrderID   int32 `json:"order_id"`
	PaymentID int32 `json:"payment_id"`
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

func NewPaymentService(db *sql.DB, orderClient *client.OrderClient, inventoryCli *invclient.InventoryClient, keyID, keySecret, webhookSecret string) *PaymentService {
	return &PaymentService{
		db:         db,
		oc:         orderClient,
		invCli:     inventoryCli,
		razorpay:   &RazorpayConfig{KeyID: keyID, KeySecret: keySecret, WebhookSecret: webhookSecret, BaseURL: "https://api.razorpay.com/v1"},
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

// InitSchema creates the payments table if it does not already exist.
// Includes ALTER TABLE migrations for existing databases.
func (s *PaymentService) InitSchema(ctx context.Context) error {
	const q = `
		CREATE TABLE IF NOT EXISTS payments (                                                                 
            payment_id          SERIAL PRIMARY KEY,                                                           
            order_id            INT NOT NULL,                                                                 
            customer_id         INT NOT NULL,                                                                 
            amount_poisa        BIGINT NOT NULL CHECK (amount_poisa > 0),                                     
            currency            CHAR(3) NOT NULL DEFAULT 'INR' CHECK (currency ~ '^[A-Z]{3}$'),               
            payment_method      TEXT NOT NULL CHECK (length(trim(payment_method)) > 0),                       
            status              TEXT NOT NULL DEFAULT 'INITIATED'                                             
                CHECK (status IN                                                                              
                ('INITIATED','PENDING','AUTHORIZED','SUCCESS','FAILED','PARTIALLY_REFUNDED','REFUNDED')),     
            transaction_id      TEXT,                                                                         
            idempotency_key     TEXT NOT NULL,                                                                
            razorpay_order_id   TEXT,                                                                         
            razorpay_payment_id TEXT,                                                                         
            razorpay_signature  TEXT,                                                                         
            failure_reason      TEXT,                                                                         
            created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),                                           
            updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()                                            
        );                                                                                                    
        -- Migration helpers for existing DBs                                                                 
        ALTER TABLE payments ADD COLUMN IF NOT EXISTS currency CHAR(3) NOT NULL DEFAULT 'INR';                
        ALTER TABLE payments ADD COLUMN IF NOT EXISTS idempotency_key TEXT;                                   
        ALTER TABLE payments ADD COLUMN IF NOT EXISTS failure_reason TEXT;                                    
        ALTER TABLE payments ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();          
        DROP INDEX IF EXISTS uq_payments_order_id;                                                            
        -- Remove duplicate floating-point column once migrated:                                              
        -- ALTER TABLE payments DROP COLUMN IF EXISTS amount;                                                 
        CREATE INDEX IF NOT EXISTS idx_payments_order_id ON payments(order_id);                               
        CREATE INDEX IF NOT EXISTS idx_payments_status_updated ON payments(status, updated_at);               
        CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_idempotency_key ON payments(idempotency_key) WHERE      
        idempotency_key IS NOT NULL;                                                                          
        CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_razorpay_order_id ON payments(razorpay_order_id)        
        WHERE razorpay_order_id IS NOT NULL;                                                                  
        CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_razorpay_payment_id ON payments(razorpay_payment_id)    
        WHERE razorpay_payment_id IS NOT NULL;                                                                
        -- Allow multiple FAILED attempts for retry history (#19), but at most ONE active/succeeded payment   
        per order (#3, #27, #28).                                                                             
        CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_active_order ON payments(order_id)                      
            WHERE status IN ('INITIATED','PENDING','AUTHORIZED','SUCCESS','PARTIALLY_REFUNDED','REFUNDED');   
        CREATE TABLE IF NOT EXISTS refunds (                                                                  
            refund_id          SERIAL PRIMARY KEY,                                                            
            payment_id         INT NOT NULL REFERENCES payments(payment_id),                                  
            amount_poisa       BIGINT NOT NULL CHECK (amount_poisa > 0),                                      
            status             TEXT NOT NULL DEFAULT 'INITIATED'                                              
                CHECK (status IN ('INITIATED','PROCESSED','FAILED')),                                         
            idempotency_key    TEXT NOT NULL UNIQUE,                                                          
            razorpay_refund_id TEXT UNIQUE,                                                                   
            reason             TEXT,                                                                          
            failure_reason     TEXT,                                                                          
            created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),                                            
            updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()                                             
        );                                                                                                    
        CREATE INDEX IF NOT EXISTS idx_refunds_payment_id ON refunds(payment_id);                             
        CREATE TABLE IF NOT EXISTS webhook_events (                                                           
            razorpay_event_id   TEXT PRIMARY KEY,                                                             
            event_type          TEXT NOT NULL,                                                                
            razorpay_order_id   TEXT,                                                                         
            razorpay_payment_id TEXT,                                                                         
            payload             JSONB NOT NULL,                                                               
            processed_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()                                            
        );                                                                                                    
        CREATE TABLE IF NOT EXISTS payment_audit_logs (                                                       
            audit_id   BIGSERIAL PRIMARY KEY,                                                                 
            payment_id INT REFERENCES payments(payment_id),                                                   
            order_id   INT,                                                                                   
            event_type TEXT NOT NULL,                                                                         
            old_status TEXT,                                                                                  
            new_status TEXT,                                                                                  
            actor      TEXT NOT NULL,                                                                         
            metadata   JSONB,                                                                                 
            created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()                                                     
        );                                                                                                    
        CREATE INDEX IF NOT EXISTS idx_audit_payment_id ON payment_audit_logs(payment_id);                    
        CREATE TABLE IF NOT EXISTS payment_outbox (                                                           
            outbox_id  BIGSERIAL PRIMARY KEY,                                                                 
            event_type TEXT NOT NULL CHECK (event_type IN ('ORDER_PAID','INVENTORY_CONFIRM')),                
            payment_id INT NOT NULL REFERENCES payments(payment_id),                                          
            order_id   INT NOT NULL,                                                                          
            payload    JSONB NOT NULL,                                                                        
            status     TEXT NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','DONE','FAILED')),         
            attempts   INT NOT NULL DEFAULT 0,                                                                
            last_error TEXT,                                                                                  
            created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),                                                    
            updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()                                                     
        );                                                                                                    
        CREATE INDEX IF NOT EXISTS idx_outbox_pending ON payment_outbox(status, created_at);                  
	`
	if _, err := s.db.ExecContext(ctx, q); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	return nil
}

// razorpayRequest makes an authenticated request to Razorpay API.
func (s *PaymentService) razorpayRequest(ctx context.Context, method, path string, body interface{}) ([]byte, error) {
	var reqBody []byte
	var err error
	if body != nil {
		reqBody, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, s.razorpay.BaseURL+path, bytes.NewReader(reqBody))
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

func (s *PaymentService) writeAuditTx(ctx context.Context, tx *sql.Tx, paymentID *int32, orderID int32, eventType, oldStatus, newStatus, actor string, meta map[string]any) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		raw = []byte("{}")
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO payment_audit_logs(payment_id, order_id, event_type, old_status, new_status, actor, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, paymentID, orderID, eventType, nullIfEmpty(oldStatus), nullIfEmpty(newStatus), actor, string(raw))
	return err
}

func (s *PaymentService) enqueueSuccessOutboxTx(ctx context.Context, tx *sql.Tx, paymentID, orderID int32) error {
	payload, _ := json.Marshal(outboxPayload{
		OrderID:   orderID,
		PaymentID: paymentID,
	})
	for _, evType := range []string{
		"ORDER_PAID",
		"INVENTORY_CONFIRM",
	} {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO payment_outbox(event_type, payment_id, order_id, payload) 
			VALUES ($1, $2, $3, %4)
		`, evType, paymentID, orderID, string(payload)); err != nil {
			return err
		}
	}
	return nil
}

// CreatePayment creates a payment record and creates a real Razorpay order (test mode).
func (s *PaymentService) CreatePayment(ctx context.Context, req *payments.CreatePaymentRequest) (*types.CreatePaymentResult, error) {

	if req == nil || req.OrderId <= 0 || req.CustomerId <= 0 {
		return nil, ErrInvalidPayment
	}
	method := strings.TrimSpace(req.PaymentMethod)
	if method == "" {
		return nil, fmt.Errorf("%w: payment_method is required", ErrInvalidPayment)
	}

	idempotencyKey := strings.TrimSpace(req.IdempotencyKey)
	if idempotencyKey == "" {
		return nil, fmt.Errorf("%w: idemptency key is required", ErrInvalidPayment)
	}

	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = DefaultCurrency
	}

	if currency != DefaultCurrency {
		return nil, fmt.Errorf("%w: currenct is not supported %s", ErrCurrencyMismatch, currency)
	}

	//check idempotency
	if existing, rzpOrderID, err := s.getByIdempotencyKey(ctx, idempotencyKey); err == nil {
		if existing.OrderId != req.OrderId || existing.CustomerId != req.CustomerId {
			return nil, ErrIdempotencyConflict
		}

		if rzpOrderID == "" && existing.Status == StatusInitiated {
			rzpOrder, recErr := s.findOrCreateRazorpayOrder(ctx, existing.PaymentId, existing.OrderId, existing.CustomerId, existing.AmountPoisa, existing.Currency)
			if recErr != nil {
				return nil, recErr
			}
			if updErr := s.attachRazorpayOrderID(ctx, existing.PaymentId, rzpOrder.ID); updErr != nil {
				return nil, updErr
			}
			existing.Status = StatusPending
			rzpOrderID = rzpOrder.ID
		}
		return &types.CreatePaymentResult{Payment: existing, RazorpayOrderID: rzpOrderID}, nil
	} else if !errors.Is(err, ErrPaymentNotFound) {
		return nil, err
	}

	//Validate order via gRPC status code
	order, err := s.oc.GetOrder(ctx, req.OrderId)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, ErrInvalidOrderID
		}
		return nil, fmt.Errorf("order lookup failed: %w", err)
	}
	if order == nil || order.OrderId != req.OrderId {
		return nil, ErrInvalidOrderID
	}
	// giving customar ownership
	if order.CustomerId != req.CustomerId {
		return nil, fmt.Errorf("%w: custmer %d is not the owner of order %d", ErrUnauthorized, req.CustomerId, req.OrderId)
	}
	//validate order status before creating payment
	if order.Status != "PENDING" {
		return nil, fmt.Errorf("%w: order status is %s", ErrInvalidOrderState, order.Status)
	}

	// Derive amount server-side from the order (amount_poisa is in minor units).
	amountPoisa := order.AmountPoisa
	if amountPoisa <= 0 {
		return nil, fmt.Errorf("%w: order %d has invalid amount", ErrInvalidPayment, req.OrderId)
	}

	//Insert local row inside A Transaction
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	var paymentID int32
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO payments (order_id, customer_id, amount_poisa, currency, payment_method, status, idempotency_key) VALUES($1, $2, $3, $4, $5, $6, $7) RETURNING payment_id`,
		req.OrderId, req.CustomerId, amountPoisa, currency, method, StatusInitiated, idempotencyKey,
	).Scan(&paymentID); err != nil {
		if isUniqueViolation(err) {
			if strings.Contains(err.Error(), "uq_payments_idempotency_key") {
				return nil, ErrIdempotencyConflict
			}
			return nil, ErrPaymentDuplicate
		}
		return nil, fmt.Errorf("insert paymnet: %w", err)
	}
	txID := fmt.Sprintf("TXN-%d-%d", req.OrderId, req.CustomerId)
	if _, err := tx.ExecContext(ctx, `
		UPDATE payments SET transaction_id = $1 WHERE payment_id = $2
	`, txID, paymentID); err != nil {
		return nil, fmt.Errorf("set transaction_id: %w", err)
	}
	if err := s.writeAuditTx(ctx, tx, &paymentID, req.OrderId, "PAYMENT_CREATED", "", StatusInitiated, fmt.Sprintf("customer:%d", req.CustomerId), map[string]any{
		"amount_poisa": amountPoisa,
		"currency":     currency,
	}); err != nil {
		return nil, fmt.Errorf("audit payment created: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create payment: %w", err)
	}
	// Create real Razorpay order (test mode).
	//  Look up existing Razorpay order by unique receipt before creating a new one.
	rzpOrder, err := s.findOrCreateRazorpayOrder(ctx, paymentID, req.OrderId, req.CustomerId, amountPoisa, currency)
	if err != nil {
		return nil, err
	}
	if err := s.attachRazorpayOrderID(ctx, paymentID, rzpOrder.ID); err != nil {
		return nil, err
	}

	return &types.CreatePaymentResult{
		Payment: &payments.Payment{
			PaymentId:     paymentID,
			OrderId:       req.OrderId,
			CustomerId:    req.CustomerId,
			PaymentMethod: method,
			Status:        StatusPending,
			TransactionId: txID,
			AmountPoisa:   amountPoisa,
			Currency:      currency,
		},
		RazorpayOrderID: rzpOrder.ID,
	}, nil
}

func (s *PaymentService) findOrCreateRazorpayOrder(ctx context.Context, paymentID, orderID, customerID int32, amountPoisa int64, currency string) (*RazorpayOrderResponse, error) {
	receipt := fmt.Sprintf("pay_%d_ord_%d", paymentID, orderID)

	if body, err := s.razorpayRequest(ctx, "GET", "/orders?receipt="+url.QueryEscape(receipt), nil); err == nil {
		var list RazorpayOrdersListResponse
		if json.Unmarshal(body, &list) == nil && len(list.Items) > 0 {
			return &list.Items[0], nil
		}
	}
	body, err := s.razorpayRequest(ctx, "POST", "/orders", RazorpayOrderRequest{
		Amount:         amountPoisa,
		Currency:       currency,
		Receipt:        receipt,
		PaymentCapture: 1,
		Notes: map[string]string{
			"payment_id":  fmt.Sprintf("%d", paymentID),
			"order_id":    fmt.Sprintf("%d", orderID),
			"customer_id": fmt.Sprintf("%d", customerID),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("razorpay create order: %w", err)
	}
	var orderres RazorpayOrderResponse
	if err := json.Unmarshal(body, &orderres); err != nil {
		return nil, fmt.Errorf("parse razorpay oredr response: %w", err)
	}
	return &orderres, nil
}

func (s *PaymentService) attachRazorpayOrderID(ctx context.Context, paymentID int32, rzpOrderID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var orderID int32
	if err := tx.QueryRowContext(ctx, `
		UPDATE payments SET razorpay_order_id = $1, status = $2, updated_at = NOW() WHERE payment_id = $3 AND status = 'INITIATED'
		RETURNING order_id
	`, rzpOrderID, StatusPending, paymentID).Scan(&orderID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("attach Razorpay order id: %w", err)
	}
	if err := s.writeAuditTx(ctx, tx, &paymentID, orderID, "GATEWAY_ORDER_ATTACHED", StatusInitiated, StatusPending, "system", map[string]any{
		"razorpay_order_id": rzpOrderID,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// VerifyPayment verifies Razorpay payment by fetching payment status from Razorpay API.
// On success: updates payment → SUCCESS, order → PAID, inventory → CONFIRMED.
// On failure: updates payment → FAILED, order → FAILED, inventory → RELEASED.
func (s *PaymentService) VerifyPayment(ctx context.Context, paymentID, customerID int32, razorpayPaymentID, razorpaySignature string) (*payments.Payment, error) {

	razorpayPaymentID = strings.TrimSpace(razorpayPaymentID)
	razorpaySignature = strings.TrimSpace(razorpaySignature)

	if paymentID <= 0 || razorpayPaymentID == "" || razorpaySignature == "" {
		return nil, ErrInvalidPayment
	}
	var storedRzpayOrderID, currency, currentStatus string
	var orderID, ownerID int32
	var amountPoisa int64

	if err := s.db.QueryRowContext(ctx, `
		SELECT order_id, customer_id, amount_poisa, currency, status, COALESCE(razorpay_order_id, '')
		FROM payments WHERE payment_id = $1
	`, paymentID).Scan(&orderID, &ownerID, &amountPoisa, &currency, &currentStatus, &storedRzpayOrderID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPaymentNotFound
		}
		return nil, err
	}
	if customerID > 0 && ownerID != customerID {
		return nil, ErrPaymentNotFound
	}
	if currentStatus != StatusSuccess {
		return s.GetPayment(ctx, paymentID, customerID)
	}
	if currentStatus != StatusPending && currentStatus != StatusAuthorized {
		return nil, ErrPaymentNotPending
	}

	if storedRzpayOrderID == "" {
		return nil, fmt.Errorf("%w: missing razorpay_order_id", ErrInvalidPayment)
	}
	if !verifyCheckoutSignature(storedRzpayOrderID, razorpayPaymentID, razorpaySignature, s.razorpay.KeySecret) {
		s.recordAudit(ctx, paymentID, orderID, "INVALID_SIGNATURE", currentStatus, currentStatus, fmt.Sprintf("customer: %d", customerID), map[string]any{
			"razorpay_payment_id": razorpayPaymentID,
		})
		return nil, fmt.Errorf("%w: invalid razorpay signature", ErrInvalidPayment)
	}
	// Fetch authoritative state from Razorpay before multitative db
	respBody, err := s.razorpayRequest(ctx, "GET", "/payments/"+url.PathEscape(razorpayPaymentID), nil)
	if err != nil {
		return nil, fmt.Errorf("razorpay fetch payment: %w", err)
	}
	var rp RazorpayPaymentResponse
	if err := json.Unmarshal(respBody, &rp); err != nil {
		return nil, fmt.Errorf("parse razorpay payment response: %w", err)
	}

	if rp.ID != razorpayPaymentID || rp.OrderID != storedRzpayOrderID {
		s.recordAudit(ctx, paymentID, orderID, "GATEWAY_MISMATCH", currentStatus, currentStatus, "system", map[string]any{
			"razorpay_payment_id": rp.ID,
			"razorpay_order_id":   rp.OrderID,
		})
		return nil, ErrInvalidOrderID
	}

	if rp.Amount != amountPoisa {
		s.recordAudit(ctx, paymentID, orderID, "AMOUNT_MISMATCH", currentStatus, currentStatus, "system", map[string]any{
			"stored":   amountPoisa,
			"razorpay": rp.Amount,
		})
		return nil, ErrOrderAmountMismatch
	}

	if !strings.EqualFold(rp.Currency, currency) {
		s.recordAudit(ctx, paymentID, orderID, "CURRENCY_MISMATCH", currentStatus, currentStatus, "system", map[string]any{
			"stored":   currency,
			"razorpay": rp.Currency,
		})
		return nil, ErrCurrencyMismatch
	}

	// #12: Only "captured" is SUCCESS. "authorized"
	//stays AUTHORIZED until captured!
	var newStatus string
	switch rp.Status {
	case "captured":
		newStatus = StatusSuccess
	case "authorized":
		newStatus = StatusAuthorized
	case "failed":
		newStatus = StatusFailed
	default:
		return nil, fmt.Errorf("%w: unexpected razorpay status %s", ErrInvalidPayment, rp.Status)
	}

	if err := s.applyPaymentTransition(ctx, paymentID, newStatus, rp.ID, razorpaySignature, rp.ErrorDescription, fmt.Sprintf("verify:customer:%d", customerID),
		map[string]any{
			"razorpay_status": rp.Status,
			"error_code":      rp.ErrorCode,
			"error_reason":    rp.ErrorReason,
		}); err != nil {
		return nil, err
	}
	return s.GetPayment(ctx, paymentID, customerID)
}

// applyPaymentTransition locks the payment row (FOR UPDATE), validates state machine, writes audit log, and enqueues outbox events inside a single SQL transaction.
func (s *PaymentService) applyPaymentTransition(ctx context.Context, paymentID int32, targetStatus, rzpPaymentID, rzpSig, failureReason, actor string, meta map[string]any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var currentStatus string
	var orderID int32
	if err := tx.QueryRowContext(ctx, `
            SELECT order_id, status FROM payments WHERE payment_id = $1 FOR UPDATE
        `, paymentID).Scan(&orderID, &currentStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPaymentNotFound
		}
		return err
	}

	// Idempotent no-op.
	if currentStatus == targetStatus {
		return tx.Commit()
	}
	if !isValidPaymentTransition(currentStatus, targetStatus) {
		return fmt.Errorf("%w: invalid transition %s-> %s", ErrPaymentNotPending, currentStatus, targetStatus)
	}

	if _, err := tx.ExecContext(ctx, `
            UPDATE payments
            SET status = $1,
                razorpay_payment_id = COALESCE(NULLIF($2, ''), razorpay_payment_id),
                razorpay_signature  = COALESCE(NULLIF($3, ''), razorpay_signature),
                failure_reason      = COALESCE(NULLIF($4, ''), failure_reason),
                updated_at          = NOW() WHERE payment_id = $5
        `, targetStatus, rzpPaymentID, rzpSig,
		failureReason, paymentID); err != nil {
		return fmt.Errorf("update payment: %w", err)
	}

	if err := s.writeAuditTx(ctx, tx, &paymentID, orderID, "STATUS_CHANGED", currentStatus, targetStatus, actor, meta); err != nil {
		return err
	}
	// #15, #16: Enqueue downstream Order/Inventory updates atomically in DB.
	if targetStatus == StatusSuccess {
		if err := s.enqueueSuccessOutboxTx(ctx, tx,
			paymentID, orderID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func isValidPaymentTransition(from, to string) bool {
	switch from {
	case StatusInitiated:
		return to == StatusPending || to ==
			StatusFailed
	case StatusPending:
		return to == StatusAuthorized || to ==
			StatusSuccess || to == StatusFailed
	case StatusAuthorized:
		return to == StatusSuccess || to ==
			StatusFailed
	case StatusSuccess:
		return to == StatusPartiallyRefunded || to ==
			StatusRefunded
	case StatusPartiallyRefunded:
		return to == StatusRefunded
	default:
		return false
	}
}

// FailPayment marks a payment as failed and releases stock / updates order.
func (s *PaymentService) FailPayment(ctx context.Context, paymentID, customerID int32, reason string) (*payments.Payment, error) {
	if paymentID <= 0 {
		return nil, ErrInvalidPayment
	}
	p, err := s.GetPayment(ctx, paymentID, customerID)
	if err != nil {
		return nil, err
	}
	if err := s.applyPaymentTransition(ctx, paymentID,
		StatusFailed, "", "", reason,
		fmt.Sprintf("customer:%d", customerID),
		map[string]any{
			"reason": reason,
		}); err != nil {
		return nil, err
	}
	p.Status = StatusFailed
	return p, nil
}

func (s *PaymentService) RefundPayment(ctx context.Context, paymentID int32, amountPoisa int64, idempotencyKey, reason string) (*types.RefundResult, error) {
	idempotencyKey = strings.TrimSpace(idempotencyKey)

	if paymentID <= 0 || amountPoisa <= 0 || idempotencyKey == "" {
		return nil, ErrInvalidPayment
	}
	//idempotency check
	var existing types.RefundResult
	var existingAmt int64
	var existingPaymentID int32

	if err := s.db.QueryRowContext(ctx, `
		SELECT refund_id, payment_id, amount_poisa, status, COALESCE(razorpay_refund_id, '') FROM refunds WHERE idempotency_key = $1
	`, idempotencyKey).Scan(&existing.RefundID, &existingPaymentID, &existingAmt, &existing.Status, &existing.RazorpayRefundID); err == nil {
		if existingPaymentID != paymentID || existingAmt != amountPoisa {
			return nil, ErrIdempotencyConflict
		}
		existing.PaymentID = existingPaymentID
		return &existing, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// #28: Lock payment row while computing refundable balance.
	var orderID int32
	var capturedAmount int64
	var status string
	var rzpPaymentID sql.NullString
	if err := tx.QueryRowContext(ctx, `
		SELECT order_id, amount_poisa, status, razorpay_payment_id FROM payments WHERE payment_id = $1 FOR UPDATE    
	`, paymentID).Scan(&orderID, &capturedAmount,
		&status, &rzpPaymentID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPaymentNotFound
		}
		return nil, err
	}
	if (status != StatusSuccess && status != StatusPartiallyRefunded) || !rzpPaymentID.Valid || rzpPaymentID.String == "" {
		return nil, ErrPaymentNotRefundable
	}
	var alreadyCommitted int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(amount_poisa), 0) FROM refunds WHERE payment_id = $1 AND status IN ('INITIATED','PROCESSED')                         
	`, paymentID).Scan(&alreadyCommitted); err != nil {
		return nil, err
	}
	// #21: Prevent refunding more than remaining balance.
	if amountPoisa > capturedAmount-alreadyCommitted {
		return nil, fmt.Errorf("%w: requested=%d, remaining=%d", ErrInvalidRefundAmount, amountPoisa, capturedAmount-alreadyCommitted)
	}

	var refundID int32
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO refunds (payment_id, amount_poisa, status, idempotency_key, reason) VALUES ($1, $2, $3, $4, $5) RETURNING refund_id                               
	`, paymentID, amountPoisa, RefundInitiated, idempotencyKey, nullIfEmpty(reason)).Scan(&refundID); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrIdempotencyConflict
		}
		return nil, err
	}
	if err := s.writeAuditTx(ctx, tx, &paymentID, orderID, "REFUND_INITIATED", status, status, "admin", map[string]any{
		"refund_id":    refundID,
		"amount_poisa": amountPoisa,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	// Call Razorpay refund API.
	respBody, err := s.razorpayRequest(ctx, "POST", fmt.Sprintf("/payments/%s/refund", url.PathEscape(rzpPaymentID.String)), RazorpayRefundRequest{
		Amount: amountPoisa,
		Notes:  map[string]string{"refund_id": fmt.Sprintf("%d", refundID), "reason": reason},
	})
	if err != nil {
		// Leave as INITIATED for reconciliation unless it's a definitive 4xx rejection.
		if strings.Contains(err.Error(), "status=400") || strings.Contains(err.Error(), "status=422") {
			_, _ = s.db.ExecContext(ctx, `UPDATE refunds SET status = $1, failure_reason = $2, updated_at = NOW() WHERE refund_id = $3
			`, RefundFailed, err.Error(), refundID)
		}
		return nil, err
	}
	var rr RazorpayRefundResponse
	if err := json.Unmarshal(respBody, &rr); err != nil {
		return nil, fmt.Errorf("parse razorpay refund: %w", err)
	}

	// #23: Keep refund as INITIATED unless Razorpay explicitly reports "processed".
	refundStatus := RefundInitiated
	if rr.Status == "processed" {
		refundStatus = RefundProcessed
	} else if rr.Status == "failed" {
		refundStatus = RefundFailed
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE refunds SET razorpay_refund_id = $1, status = $2, updated_at = NOW() WHERE refund_id = $3                                              
	`, rr.ID, refundStatus, refundID); err != nil {
		return nil, err
	}
	if refundStatus == RefundProcessed {
		_ = s.updatePaymentRefundStatus(ctx, paymentID)
	}

	return &types.RefundResult{
		RefundID:         refundID,
		PaymentID:        paymentID,
		Status:           refundStatus,
		RazorpayRefundID: rr.ID,
	}, nil
}

// HandleWebhook fixes #13, #14, #23, #29.
func (s *PaymentService) HandleWebhook(ctx context.Context, req *payments.PaymentWebhookRequest) error {
	if req == nil || req.RazorpayEventId == "" || req.RazorpaySignature == "" || req.Payload == "" {
		return ErrInvalidPayment
	}
	if !verifyHMAC(req.Payload, req.RazorpaySignature, s.razorpay.WebhookSecret) {
		return ErrInvalidWebhookSig
	}

	var env webhookEnvelope
	if err := json.Unmarshal([]byte(req.Payload), &env); err != nil {
		return fmt.Errorf("parse webhook payload: %w", err)
	}
	eventType := req.EventType
	if eventType == "" {
		eventType = env.Event
	}

	// #14: Deduplicate webhook event atomically via PRIMARY KEY.
	res, err := s.db.ExecContext(ctx, `
				INSERT INTO webhook_events (razorpay_event_id, event_type, razorpay_order_id, razorpay_payment_id, payload) VALUES ($1, $2, $3, $4, $5::jsonb) ON CONFLICT (razorpay_event_id) DO NOTHING        
			`, req.RazorpayEventId, eventType, nullIfEmpty(req.RazorpayOrderId), nullIfEmpty(req.RazorpayPaymentId), req.Payload)
	if err != nil {
		return err
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return nil // already processed
	}

	switch eventType {
	case "payment.captured", "payment.authorized", "payment.failed":
		rp := env.Payload.Payment.Entity
		if rp.OrderID == "" {
			return nil
		}
		var paymentID int32
		var amountPoisa int64
		var currency string
		if err := s.db.QueryRowContext(ctx, `             
					SELECT payment_id, amount_poisa, currency FROM payments WHERE razorpay_order_id = $1    
				`, rp.OrderID).Scan(&paymentID, &amountPoisa, &currency); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if eventType == "payment.captured" {
			if rp.Amount != amountPoisa || !strings.EqualFold(rp.Currency, currency) {
				s.recordAudit(ctx, paymentID, 0, "WEBHOOK_MISMATCH", "", "", "webhook", map[string]any{
					"event_id": req.RazorpayEventId,
					"amount":   rp.Amount,
					"currency": rp.Currency,
				})
				return ErrOrderAmountMismatch
			}
			return s.applyPaymentTransition(ctx, paymentID, StatusSuccess, rp.ID, "", "", "webhook", map[string]any{"event_id": req.RazorpayEventId})
		}
		if eventType == "payment.authorized" {
			return s.applyPaymentTransition(ctx, paymentID, StatusAuthorized, rp.ID, "", "", "webhook", map[string]any{"event_id": req.RazorpayEventId})
		}
		return s.applyPaymentTransition(ctx, paymentID, StatusFailed, rp.ID, "", rp.ErrorDescription, "webhook", map[string]any{
			"event_id":   req.RazorpayEventId,
			"error_code": rp.ErrorCode,
		})

	case "refund.processed", "refund.failed":
		rr := env.Payload.Refund.Entity
		newStatus := RefundProcessed
		if eventType == "refund.failed" {
			newStatus = RefundFailed
		}
		var paymentID int32
		if err := s.db.QueryRowContext(ctx, `             
			UPDATE refunds SET status = $1, updated_at = NOW() WHERE razorpay_refund_id = $2 RETURNING payment_id                          
		`, newStatus, rr.ID).Scan(&paymentID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if newStatus == RefundProcessed {
			return s.updatePaymentRefundStatus(ctx, paymentID)
		}
	}
	return nil
}

func (s *PaymentService) updatePaymentRefundStatus(ctx context.Context, paymentID int32) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var orderID int32
	var captured int64
	var currentStatus string
	if err := tx.QueryRowContext(ctx, `
            SELECT order_id, amount_poisa, status FROM payments WHERE payment_id = $1 FOR UPDATE         
        `, paymentID).Scan(&orderID, &captured, &currentStatus); err != nil {
		return err
	}
	var processed int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount_poisa), 0) FROM refunds WHERE payment_id = $1 AND status = 'PROCESSED'                                       
        `, paymentID).Scan(&processed); err != nil {
		return err
	}
	target := StatusPartiallyRefunded
	if processed >= captured {
		target = StatusRefunded
	}
	if currentStatus == target {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE payments SET status = $1, updated_at = NOW() WHERE payment_id = $2`, target, paymentID); err != nil {
		return err
	}
	if err := s.writeAuditTx(ctx, tx, &paymentID, orderID, "REFUND_STATUS_UPDATED", currentStatus, target, "system", map[string]any{
		"refunded_poisa": processed,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// StartOutboxWorker fixes #15 & #16 by reliably delivering ORDER_PAID & INVENTORY_CONFIRM updates.
func (s *PaymentService) StartOutboxWorker(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.processOutboxBatch(ctx)
		}
	}
}

func (s *PaymentService) processOutboxBatch(ctx context.Context) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	rows, err := tx.QueryContext(ctx, `
            SELECT outbox_id, event_type, payment_id, order_id FROM payment_outbox WHERE status = 'PENDING' AND attempts < 10 ORDER BY outbox_id LIMIT 20 FOR UPDATE SKIP LOCKED                            
        `)
	if err != nil {
		_ = tx.Rollback()
		return
	}
	type item struct {
		id        int64
		eventType string
		paymentID int32
		orderID   int32
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.eventType, &it.paymentID, &it.orderID); err == nil {
			items = append(items, it)
		}
	}
	rows.Close()
	if err := tx.Commit(); err != nil {
		return
	}
	for _, it := range items {
		var opErr error
		switch it.eventType {
		case "ORDER_PAID":
			opErr = s.oc.UpdateOrderStatus(ctx, it.orderID, "PAID", it.paymentID)
		case "INVENTORY_CONFIRM":
			opErr = s.invCli.ConfirmStock(ctx, fmt.Sprintf("res_%d", it.orderID))
		}
		if opErr != nil {
			_, _ = s.db.ExecContext(ctx, `                
                    UPDATE payment_outbox SET attempts = attempts + 1, last_error = $1, updated_at = NOW() WHERE outbox_id = $2   
                `, opErr.Error(), it.id)
			log.Printf("[OUTBOX] retry failed id=%d type=%s err=%v", it.id, it.eventType, opErr)
			continue
		}
		_, _ = s.db.ExecContext(ctx, `                    
            UPDATE payment_outbox SET status = 'DONE', updated_at = NOW() WHERE outbox_id = $1       
        `, it.id)
	}
}

// StartReconciler fixes #17 & #30 by checking stale INITIATED/PENDING/AUTHORIZED payments against Razorpay.
func (s *PaymentService) StartReconciler(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.reconcileStalePayments(ctx)
		}
	}
}

func (s *PaymentService) reconcileStalePayments(ctx context.Context) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT payment_id, order_id, customer_id, amount_poisa, currency, status, COALESCE(razorpay_order_id, '') FROM payments WHERE status IN ('INITIATED','PENDING','AUTHORIZED') AND updated_at < NOW() - INTERVAL '2 minutes' LIMIT 20                                          
    `)
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var pid, oid, cid int32
		var amt int64
		var cur, st, rzpOID string
		if err := rows.Scan(&pid, &oid, &cid, &amt, &cur, &st, &rzpOID); err != nil {
			continue
		}
		if rzpOID == "" {
			if ro, err := s.findOrCreateRazorpayOrder(ctx, pid, oid, cid, amt, cur); err == nil {
				_ = s.attachRazorpayOrderID(ctx, pid, ro.ID)
			}
			continue
		}
		body, err := s.razorpayRequest(ctx, "GET", fmt.Sprintf("/orders/%s/payments", url.PathEscape(rzpOID)), nil)
		if err != nil {
			continue
		}
		var list RazorpayOrderPaymentsResponse
		if json.Unmarshal(body, &list) != nil {
			continue
		}
		for _, rp := range list.Items {
			if rp.Amount != amt || !strings.EqualFold(rp.Currency, cur) {
				continue
			}
			if rp.Status == "captured" {
				_ = s.applyPaymentTransition(ctx, pid, StatusSuccess, rp.ID, "", "", "reconciler", nil)
				break
			}
			if rp.Status == "authorized" && st == StatusPending {
				_ = s.applyPaymentTransition(ctx, pid, StatusAuthorized, rp.ID, "", "", "reconciler", nil)
			}
		}
	}
}

// GetPayment fixes #5 (ownership check), #25/#26 (no Amount float field).
func (s *PaymentService) GetPayment(ctx context.Context, paymentID, customerID int32) (*payments.Payment, error) {
	p := &payments.Payment{}
	var txID sql.NullString
	if err := s.db.QueryRowContext(ctx, `
            SELECT payment_id, order_id, customer_id, amount_poisa, currency, payment_method, status, transaction_id FROM payments WHERE payment_id = $1               
        `, paymentID).Scan(&p.PaymentId, &p.OrderId, &p.CustomerId, &p.AmountPoisa, &p.Currency, &p.PaymentMethod, &p.Status, &txID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPaymentNotFound
		}
		return nil, fmt.Errorf("get payment: %w", err)
	}
	if customerID > 0 && p.CustomerId != customerID {
		return nil, ErrUnauthorized
	}
	if txID.Valid {
		p.TransactionId = txID.String
	}
	return p, nil
}

// GetPayments fixes #5 (ownership filter), #25/#26.
func (s *PaymentService) GetPayments(ctx context.Context, orderID, customerID int32) ([]*payments.Payment, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT payment_id, order_id, customer_id, amount_poisa, currency, payment_method, status, transaction_id FROM payments WHERE order_id = $1 AND ($2 = 0 OR customer_id = $2) ORDER BY payment_id DESC                          
	`, orderID, customerID)
	if err != nil {
		return nil, fmt.Errorf("get payments: %w", err)
	}
	defer rows.Close()

	result := make([]*payments.Payment, 0)
	for rows.Next() {
		p := &payments.Payment{}
		var txID sql.NullString
		if err := rows.Scan(&p.PaymentId, &p.OrderId,
			&p.CustomerId, &p.AmountPoisa, &p.Currency,
			&p.PaymentMethod, &p.Status, &txID); err != nil {
			return nil, err
		}
		if txID.Valid {
			p.TransactionId = txID.String
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func (s *PaymentService) getByIdempotencyKey(ctx context.Context, key string) (*payments.Payment, string, error) {
	p := &payments.Payment{}
	var txID, rzpOrderID sql.NullString
	if err := s.db.QueryRowContext(ctx, `
		SELECT payment_id, order_id, customer_id, amount_poisa, currency, payment_method, status, transaction_id, razorpay_order_id FROM payments WHERE idempotency_key = $1          
	`, key).Scan(&p.PaymentId, &p.OrderId, &p.CustomerId, &p.AmountPoisa, &p.Currency, &p.PaymentMethod, &p.Status, &txID, &rzpOrderID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", ErrPaymentNotFound
		}
		return nil, "", err
	}
	if txID.Valid {
		p.TransactionId = txID.String
	}
	return p, rzpOrderID.String, nil
}

func (s *PaymentService) recordAudit(ctx context.Context, paymentID, orderID int32, eventType, oldStatus, newStatus, actor string, meta map[string]any) {
	raw, _ := json.Marshal(meta)
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO payment_audit_logs (payment_id, order_id, event_type, old_status, new_status, actor, metadata) VALUES ($1, $2, $3, $4, $5, $6, $7)               
	`, paymentID, orderID, eventType,
		nullIfEmpty(oldStatus), nullIfEmpty(newStatus),
		actor, string(raw))
}
func verifyCheckoutSignature(orderID, paymentID, sig, secret string) bool {
	return verifyHMAC(orderID+"|"+paymentID, sig, secret)
}
func verifyHMAC(payload, sig, secret string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(sig), []byte(expected))
}
func nullIfEmpty(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}
func (s *PaymentService) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	e, ok := err.(interface{ Code() string })
	return ok && e.Code() == "23505"
}
