package client

import (
	"context"
	"time"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type PaymentClient struct {
	conn   *grpc.ClientConn
	client payments.PaymentServiceClient
}

func NewPaymentClient(address string) (*PaymentClient, error) {
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(
		insecure.NewCredentials(),
	),
	)
	if err != nil {
        return nil, err
    }

	return &PaymentClient{
		conn: conn,
		client: payments.NewPaymentServiceClient(conn),
	}, nil
}

func (c *PaymentClient) CreatePayment(ctx context.Context, orderID int32, customerID int32, method string, idempotencyKey, currency string) (*payments.CreatePaymentResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
    defer cancel()

	return c.client.CreatePayment(ctx, &payments.CreatePaymentRequest{
		OrderId: orderID,
		CustomerId: customerID,
		PaymentMethod: method,
		IdempotencyKey: idempotencyKey,
		Currency: currency,
	},)
}

func (c *PaymentClient) Close() error {
    return c.conn.Close()
}
