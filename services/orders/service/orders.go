package service

import (
	"context"
	"errors"
	"sync"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
)
type OrderService struct {
	mu     sync.RWMutex
	nextID int32
	orders []*orders.Order
}

func NewOrderService() *OrderService {
	return &OrderService{nextID: 1}
}

func (s *OrderService) CreateOrder(ctx context.Context, order *orders.Order) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	order.OrderId = s.nextID
	s.nextID++
	s.orders = append(s.orders, order)

	return nil
}

func (s *OrderService) GetOrder(ctx context.Context, OrderID int32) (*orders.Order, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, o := range s.orders {
		if o.GetOrderId() == OrderID {
			return o, nil
		}
	}
	return nil, errors.New("order not found")
}

func (s *OrderService) GetOrders(ctx context.Context, CustomerID int32) ([]*orders.Order, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var result []*orders.Order
	for _, o := range s.orders {
		if o.GetCustomerId()  == CustomerID {
			result = append(result, o)
		}
	}
	return result, nil
}
