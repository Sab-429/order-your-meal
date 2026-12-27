package handler

import (
	"context"
	"errors"
	"log"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
	"github.com/Sab-429/kitchen/services/payment/service"
	"github.com/Sab-429/kitchen/services/payment/types"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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
		PaymentMethod: req.PaymentMethod,
	}
	err := h.paymentsService.CreatePayment(ctx, payment)
	if err != nil {
		// Invalid order_id — return clean status in response body for frontend.
		if errors.Is(err, service.ErrInvalidOrderID) {
			log.Printf("[PAYMENT] Invalid order_id rejected: order_id=%d customer_id=%d", req.OrderId, req.CustomerId)
			return &payments.CreatePaymentResponse{
				Status: "invalid",
			}, nil
		}
		return nil, err
	}
	return &payments.CreatePaymentResponse{
		Status:        payment.Status,
		PaymentId:     payment.PaymentId,
		TransactionId: payment.TransactionId,
	}, nil
}

func (h *PaymentsgRPCHandler) VerifyPayment(ctx context.Context, req *payments.VerifyPaymentRequest) (*payments.VerifyPaymentResponse, error) {
	err := h.paymentsService.VerifyPayment(ctx, req.PaymentId, req.RazorpayPaymentId, req.RazorpaySignature)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return &payments.VerifyPaymentResponse{
		Status:    "SUCCESS",
		PaymentId: req.PaymentId,
		OrderId:   0, // will be filled by service if needed
	}, nil
}

func (h *PaymentsgRPCHandler) FailPayment(ctx context.Context, req *payments.FailPaymentRequest) (*payments.FailPaymentResponse, error) {
	err := h.paymentsService.FailPayment(ctx, req.PaymentId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return &payments.FailPaymentResponse{
		Status:    "FAILED",
		PaymentId: req.PaymentId,
		OrderId:   0,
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
