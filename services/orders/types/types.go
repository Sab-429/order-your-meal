package types

import (
	"context"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
)

type OrderService interface {
	CreateOrder(context.Context, *orders.Order) error
}
