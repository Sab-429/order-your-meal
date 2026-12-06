package service

import (
	"context"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
)


var ordersDB = make([]*orders.Order, 0)
type OrderService struct {

}

func NewOrderService() *OrderService {
	return &OrderService{}
}

func (s *OrderService) CreateOrder(ctx context.Context, order *orders.Order) error {
	ordersDB = append(ordersDB, order)
	return nil
}
