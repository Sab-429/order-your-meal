package handler

import (
	"context"
	"errors"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
	"github.com/Sab-429/kitchen/services/orders/service"
	"github.com/Sab-429/kitchen/services/orders/types"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type OrdersgRPCHandler struct {
	ordersService types.OrderService
	orders.UnimplementedOrdersServiceServer
}

func NewgRPCOrdersService(grpc *grpc.Server, ordersService types.OrderService) {
	gRPCHandler := &OrdersgRPCHandler{
		ordersService: ordersService,
	}
	orders.RegisterOrdersServiceServer(grpc, gRPCHandler)
}

func (h *OrdersgRPCHandler) CreateOrder(ctx context.Context, req *orders.CreateOrderRequest) (*orders.CreateOrderResponse, error) {
	order := &orders.Order{
		CustomerId:  req.CustomerId,
		ProductId:   req.ProductId,
		Quantity:    req.Quantity,
		AmountPoisa: req.AmountPoisa,
	}
	err := h.ordersService.CreateOrder(ctx, order)
	if err != nil {
		return nil, err
	}

	return &orders.CreateOrderResponse{
		Status:  "success",
		OrderId: order.OrderId,
	}, nil
}

func (h *OrdersgRPCHandler) GetOrder(ctx context.Context, req *orders.GetOrderRequest) (*orders.GetOrderResponse, error) {
	order, err := h.ordersService.GetOrder(ctx, req.OrderId)
	if err != nil {
		if errors.Is(err, service.ErrOrderNotFound) {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &orders.GetOrderResponse{Order: order}, nil
}

func (h *OrdersgRPCHandler) GetOrders(ctx context.Context, req *orders.GetOrdersRequest) (*orders.GetOrdersResponse, error) {
	result, err := h.ordersService.GetOrders(ctx, req.CustomerId)
	if err != nil {
		return nil, err
	}
	return &orders.GetOrdersResponse{Orders: result}, nil
}

func (h *OrdersgRPCHandler) UpdateOrderStatus(ctx context.Context, req *orders.UpdateOrderStatusRequest) (*orders.UpdateOrderStatusResponse, error) {
	err := h.ordersService.UpdateOrderStatus(ctx, req.OrderId, req.Status, req.PaymentId)
	if err != nil {
		if errors.Is(err, service.ErrOrderNotFound) {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &orders.UpdateOrderStatusResponse{
		Status:  req.Status,
		OrderId: req.OrderId,
	}, nil
}
