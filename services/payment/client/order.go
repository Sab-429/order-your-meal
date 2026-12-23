package client

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
)

type OrderClient struct {
	conn   *grpc.ClientConn
	client orders.OrdersServiceClient
}

func NewOrderClient(address string) (*OrderClient, error) {
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(
		insecure.NewCredentials(),
	))
	if err != nil {
		return nil, err
	}

	return &OrderClient{
		conn:   conn,
		client: orders.NewOrdersServiceClient(conn),
	}, nil
}

func (c *OrderClient) GetOrder(ctx context.Context, orderID int32,) (*orders.Order, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	res, err := c.client.GetOrder(ctx, &orders.GetOrderRequest{
		OrderId: orderID,
	})
	if err != nil {
		return nil, err
	}

	return res.GetOrder(), nil
}

func (c *OrderClient) UpdateOrderStatus(ctx context.Context, orderID int32, status string, paymentID int32) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	_, err := c.client.UpdateOrderStatus(ctx, &orders.UpdateOrderStatusRequest{
		OrderId:   orderID,
		Status:    status,
		PaymentId: paymentID,
	})
	return err
}

func (c *OrderClient) Close() error {
	return c.conn.Close()
}
