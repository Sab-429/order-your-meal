package types
import (
	"context"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
)

type PaymentService interface {
	CreatePayment(context.Context, *payments.Payment) error
	GetPayment(ctx context.Context, PaymentId int32) (*payments.Payment, error)
	GetPayments(ctx context.Context, OrderID int32) ([]*payments.Payment, error)
	VerifyPayment(ctx context.Context, PaymentId int32, razorpayPaymentID, razorpaySignature string) error
	FailPayment(ctx context.Context, PaymentId int32) error
}
