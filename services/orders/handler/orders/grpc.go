package handler

import (
	"context"
	"google.golang.org/grpc"
	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
	"github.com/Sab-429/kitchen/services/orders/types"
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
		OrderId: 42,
		CustomerId: 2,
		ProductId: 1,
		Quantity: 10,
	}
	err := h.ordersService.CreateOrder(ctx, order)
	if err != nil {
		return nil, err
	}

	res := &orders.CreateOrderResponse{
		Status: "success",
	}
	return res, nil
}
