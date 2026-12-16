package handler

import (
	"context"
	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
	"github.com/Sab-429/kitchen/services/payment/types"
	"google.golang.org/grpc"
)

type PaymentsgRPCHandler struct {
	paymentsService types.PaymentService
	payments.UnimplementedPaymentServiceServer
}

func NewPaymentsgRPCService(
	grpc *grpc.Server,
	paymentService types.PaymentService,
) {
	gRPCHandler := &PaymentsgRPCHandler{
		paymentsService: paymentService,
	}

	payments.RegisterPaymentServiceServer(grpc, gRPCHandler)
}

func (h *PaymentsgRPCHandler) CreatePayment(ctx context.Context, req *payments.CreatePaymentRequest) (*payments.CreatePaymentResponse, error) {

	payment := &payments.Payment{
		OrderId:       req.OrderId,
		CustomerId:    req.CustomerId,
		Amount:        req.Amount,
		PaymentMethod: req.PaymentMethod,
	}
	err := h.paymentsService.CreatePayment(ctx, payment)
	if err != nil {
		return nil, err
	}

	return &payments.CreatePaymentResponse{
		Status:        payment.Status,
		PaymentId:     payment.PaymentId,
		TransactionId: payment.TransactionId,
	}, nil
}

func (h *PaymentsgRPCHandler) GetPayment(ctx context.Context, req *payments.GetPaymentRequest) (*payments.GetPaymentResponse, error) {

	payment, err := h.paymentsService.GetPayment(ctx, req.PaymentId)
	if err != nil {
		return nil, err
	}

	return &payments.GetPaymentResponse{
		Payment: payment,
	}, nil
}

func (h *PaymentsgRPCHandler) GetPayments(
	ctx context.Context,
	req *payments.GetPaymentsRequest,
) (*payments.GetPaymentsResponse, error) {

	result, err := h.paymentsService.GetPayments(ctx, req.OrderId)
	if err != nil {
		return nil, err
	}

	return &payments.GetPaymentsResponse{
		Payments: result,
	}, nil
}
