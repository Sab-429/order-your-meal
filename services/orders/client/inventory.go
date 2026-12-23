package client

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	inventory "github.com/Sab-429/kitchen/services/common/genProto/inventory"
)

type InventoryClient struct {
	conn   *grpc.ClientConn
	client inventory.InventoryServiceClient
}

func NewInventoryClient(address string) (*InventoryClient, error) {
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(
		insecure.NewCredentials(),
	))
	if err != nil {
		return nil, err
	}

	return &InventoryClient{
		conn:   conn,
		client: inventory.NewInventoryServiceClient(conn),
	}, nil
}

func (c *InventoryClient) GetProductPrice(ctx context.Context, productID int64) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	res, err := c.client.GetProductPrice(ctx, &inventory.GetProductPriceRequest{
		ProductId: productID,
	})
	if err != nil {
		return 0, err
	}

	return res.GetPricePoisa(), nil
}

func (c *InventoryClient) ReserveStock(ctx context.Context, reservationID string, orderID int64, items map[int64]int64) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	reqItems := make([]*inventory.StockItem, 0, len(items))
	for productID, quantity := range items {
		reqItems = append(reqItems, &inventory.StockItem{
			ProductId: productID,
			Quantity:  quantity,
		})
	}

	_, err := c.client.ReserveStock(ctx, &inventory.ReserveStockRequest{
		ReservationId: reservationID,
		OrderId:       orderID,
		Items:         reqItems,
	})
	return err
}

func (c *InventoryClient) ConfirmStock(ctx context.Context, reservationID string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	_, err := c.client.ConfirmStock(ctx, &inventory.ConfirmStockRequest{
		ReservationId: reservationID,
	})
	return err
}

func (c *InventoryClient) ReleaseStock(ctx context.Context, reservationID string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	_, err := c.client.ReleaseStock(ctx, &inventory.ReleaseStockRequest{
		ReservationId: reservationID,
	})
	return err
}

func (c *InventoryClient) Close() error {
	return c.conn.Close()
}
