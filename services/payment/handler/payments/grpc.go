package handler

import (
	"context"
	"errors"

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

func NewPaymentsgRPCService(grpcServer *grpc.Server, paymentService types.PaymentService) {
	payments.RegisterPaymentServiceServer(grpcServer, &PaymentsgRPCHandler{
		paymentsService: paymentService,                                                                                                                
	})
}

func mapErr(err error) error {
	switch {
	case errors.Is(err, service.ErrPaymentNotFound), errors.Is(err, service.ErrInvalidOrderID):
		return status.Error(codes.NotFound, err.Error())                                                                                                
	case errors.Is(err, service.ErrUnauthorized), errors.Is(err, service.ErrInvalidWebhookSig):
		return status.Error(codes.PermissionDenied, err.Error())                                                                                        
	case errors.Is(err, service.ErrPaymentDuplicate), errors.Is(err, service.ErrIdempotencyConflict):
		return status.Error(codes.AlreadyExists, err.Error())                                                                                           
	case errors.Is(err, service.ErrInvalidOrderState), errors.Is(err, service.ErrPaymentNotPending), errors.Is(err, service.ErrPaymentNotRefundable):
		return status.Error(codes.FailedPrecondition, err.Error())                                                                                      
	case errors.Is(err, service.ErrInvalidPayment), errors.Is(err, service.ErrOrderAmountMismatch),
		errors.Is(err, service.ErrCurrencyMismatch), errors.Is(err, service.ErrInvalidRefundAmount):                                                    
		return status.Error(codes.InvalidArgument, err.Error())                                                                                         
	default:
		return status.Error(codes.Internal, err.Error())                                                                                                
	}
}

func (h *PaymentsgRPCHandler) CreatePayment(ctx context.Context, req *payments.CreatePaymentRequest) (*payments.CreatePaymentResponse, error) {
	res, err := h.paymentsService.CreatePayment(ctx, req)
	if err != nil {
		return nil, mapErr(err)                                                                                                                         
	}
	return &payments.CreatePaymentResponse{
		Status:          res.Payment.Status,                                                                                                            
		PaymentId:       res.Payment.PaymentId,                                                                                                         
		TransactionId:   res.Payment.TransactionId,                                                                                                     
		RazorpayOrderId: res.RazorpayOrderID,                                                                                                           
	}, nil
}

func (h *PaymentsgRPCHandler) VerifyPayment(ctx context.Context, req *payments.VerifyPaymentRequest) (*payments.VerifyPaymentResponse, error) {
	p, err := h.paymentsService.VerifyPayment(ctx, req.PaymentId, req.CustomerId, req.RazorpayPaymentId, req.RazorpaySignature)
	if err != nil {
		return nil, mapErr(err)                                                                                                                         
	}
	return &payments.VerifyPaymentResponse{
		Status:    p.Status,                                                                                                                            
		PaymentId: p.PaymentId,                                                                                                                         
		OrderId:   p.OrderId,                                                                                                                           
	}, nil
}

func (h *PaymentsgRPCHandler) FailPayment(ctx context.Context, req *payments.FailPaymentRequest) (*payments.FailPaymentResponse, error) {
	p, err := h.paymentsService.FailPayment(ctx, req.PaymentId, req.CustomerId, req.Reason)
	if err != nil {
		return nil, mapErr(err)                                                                                                                         
	}
	return &payments.FailPaymentResponse{
		Status:    p.Status,                                                                                                                            
		PaymentId: p.PaymentId,                                                                                                                         
		OrderId:   p.OrderId,                                                                                                                           
	}, nil
}

func (h *PaymentsgRPCHandler) GetPayment(ctx context.Context, req *payments.GetPaymentRequest) (*payments.GetPaymentResponse, error) {
	p, err := h.paymentsService.GetPayment(ctx, req.PaymentId, req.CustomerId)
	if err != nil {
		return nil, mapErr(err)                                                                                                                         
	}
	return &payments.GetPaymentResponse{Payment: p}, nil
}

func (h *PaymentsgRPCHandler) GetPayments(ctx context.Context, req *payments.GetPaymentsRequest) (*payments.GetPaymentsResponse, error) {
	res, err := h.paymentsService.GetPayments(ctx, req.OrderId, req.CustomerId)
	if err != nil {
		return nil, mapErr(err)                                                                                                                         
	}
	return &payments.GetPaymentsResponse{Payments: res}, nil
}

func (h *PaymentsgRPCHandler) RefundPayment(ctx context.Context, req *payments.RefundPaymentRequest) (*payments.RefundPaymentResponse, error) {
	res, err := h.paymentsService.RefundPayment(ctx, req.PaymentId, req.AmountPoisa, req.IdempotencyKey, req.Reason)
	if err != nil {
		return nil, mapErr(err)                                                                                                                         
	}
	return &payments.RefundPaymentResponse{
		Status:           res.Status,                                                                                                                   
		PaymentId:        res.PaymentID,                                                                                                                
		RazorpayRefundId: res.RazorpayRefundID,                                                                                                         
		RefundId:         res.RefundID,                                                                                                                 
	}, nil
}

func (h *PaymentsgRPCHandler) PaymentWebhook(ctx context.Context, req *payments.PaymentWebhookRequest) (*payments.PaymentWebhookResponse, error) {
	if err := h.paymentsService.HandleWebhook(ctx, req); err != nil {
		return nil, mapErr(err)                                                                                                                         
	}
	return &payments.PaymentWebhookResponse{Status: "ok", Message: "processed"}, nil
}