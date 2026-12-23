package types

import (
	"context"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
)

type OrderService interface {
	CreateOrder(context.Context, *orders.Order) error
	GetOrder(ctx context.Context, OrderID int32) (*orders.Order, error)
	GetOrders(ctx context.Context, CustomerID int32) ([]*orders.Order, error)
	UpdateOrderStatus(ctx context.Context, OrderID int32, status string, paymentID int32) error
}
