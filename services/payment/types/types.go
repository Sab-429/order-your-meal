package types

import (
	"context"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
)

type CreatePaymentResult struct {
	Payment         *payments.Payment
	RazorpayOrderID string
}
type RefundResult struct {
	RefundID         int32
	PaymentID        int32
	Status           string
	RazorpayRefundID string
}
type PaymentService interface {
	CreatePayment(ctx context.Context, req *payments.CreatePaymentRequest) (*CreatePaymentResult, error)
	GetPayment(ctx context.Context, paymentID, customerID int32) (*payments.Payment, error)
	GetPayments(ctx context.Context, orderID, customerID int32) ([]*payments.Payment, error)
	VerifyPayment(ctx context.Context, paymentID, customerID int32, razorpayPaymentID, razorpaySignature string) (*payments.Payment, error)
	FailPayment(ctx context.Context, paymentID, customerID int32, reason string) (*payments.Payment, error)
	RefundPayment(ctx context.Context, paymentID int32, amountPoisa int64, idempotencyKey, reason string) (*RefundResult, error)
	HandleWebhook(ctx context.Context, req *payments.PaymentWebhookRequest) error
}
