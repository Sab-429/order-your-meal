package orders

import (
	"context"

	order "github.com/Sab-429/kitchen/services/common/genProto/orders"
)

var ordersDb = make([]*order.Order, 0)

type OrderService struct{}

func NewOrderService() *OrderService {
	return &OrderService{}
}

func (s *OrderService) CreateOrder(ctx context.Context, order *order.Order) *order.Order {
	ordersDb = append(ordersDb, order)
	return order
}

func (s *OrderService) GetOrders(ctx context.Context) []*order.Order {
	return ordersDb
}