package inventory

import (
	"context"

	pb "github.com/Sab-429/kitchen/services/common/genProto/inventory"
	service "github.com/Sab-429/kitchen/services/inventory/service"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)


type InventoryHandler struct {
	pb.UnimplementedInventoryServiceServer
	service *service.InventoryService
}

func NewInventoryHandler(inventoryService *service.InventoryService) *InventoryHandler {
	return &InventoryHandler{
		service: inventoryService,
	}
}

func (h *InventoryHandler) AddStock(ctx context.Context, req *pb.AddStockRequest,) (*pb.AddStockResponse, error) {

	stock, err := h.service.AddStock(ctx, req.GetProductId(), req.GetQuantity(), req.GetPricePoisa())

	if err != nil {
		return nil, mapError(err)
	}
	return &pb.AddStockResponse{
		ProductId:     stock.ProductId,
		TotalQuantity: stock.TotalQuantity,
		AvailableQuantity: stock.AvailableQuantity(),
		PricePoisa:    stock.PricePoisa,
	}, nil
}

func (h *InventoryHandler) GetStock(ctx context.Context, req *pb.GetStockRequest,) (*pb.GetStockResponse, error) {

	stock, err := h.service.GetStock(ctx, req.GetProductId(),)

	if err != nil {
		return nil, mapError(err)
	}

	return &pb.GetStockResponse{
		ProductId:         stock.ProductId,
		TotalQuantity:     stock.TotalQuantity,
		ReservedQuantity:  stock.TotalQuantity,
		AvailableQuantity: stock.AvailableQuantity(),
		PricePoisa:        stock.PricePoisa,
	}, nil
}

func (h *InventoryHandler) GetProductPrice(ctx context.Context, req *pb.GetProductPriceRequest,) (*pb.GetProductPriceResponse, error) {

	pricePoisa, err := h.service.GetProductPrice(ctx, req.GetProductId())
	if err != nil {
		return nil, mapError(err)
	}

	return &pb.GetProductPriceResponse{
		ProductId:  req.GetProductId(),
		PricePoisa: pricePoisa,
	}, nil
}

func (h *InventoryHandler) ReserveStock(ctx context.Context, req *pb.ReserveStockRequest) (*pb.ReserveStockResponse, error) {

	items := make(map[int64]int64)

	for _, item := range req.GetItems() {
		if item == nil {
			return nil, status.Error(codes.InvalidArgument, "nil stock item")
		}
		if _, exists := items[item.GetProductId()]; exists {
			return nil, status.Error(codes.InvalidArgument, "duplicate product ID")
		}
		items[item.GetProductId()] = item.GetQuantity()
	}
	reservation, err := h.service.ReserveStock(ctx, req.GetReservationId(), req.GetOrderId(), items)

	if err != nil {
		return nil, mapError(err)
	}

	return &pb.ReserveStockResponse{
		ReservationId: reservation.ID,
		Status: string(reservation.Status),
	}, nil
}

func (h *InventoryHandler) ReleaseStock(ctx context.Context, req *pb.ReleaseStockRequest,) (*pb.ReleaseStockResponse, error) {

	reservation, err := h.service.ReleaseStock(ctx, req.GetReservationId())
	if err != nil {
		return nil, mapError(err)
	}
	return &pb.ReleaseStockResponse{
		ReservationId: reservation.ID,
		Status: string(reservation.Status),
	}, nil
}


func (h *InventoryHandler) ConfirmStock(ctx context.Context, req *pb.ConfirmStockRequest,) (*pb.ConfirmStockResponse, error) {

	reservation, err := h.service.ConfirmStock(ctx, req.GetReservationId(),)

	if err != nil{
		return nil, mapError(err)
	}

	return &pb.ConfirmStockResponse{
		ReservationId: reservation.ID,
		Status: string(reservation.Status),
	}, nil
}

func mapError(err error) error {

    switch {
    case err == service.ErrInvalidProductID,
        err == service.ErrInvalidQuantity,
        err == service.ErrInvalidReservation,
        err == service.ErrReservationConflict:
        return status.Error(codes.InvalidArgument, err.Error())

    case err == service.ErrStockNotFound,
        err == service.ErrReservationNotFound:
        return status.Error(codes.NotFound, err.Error())

    case err == service.ErrInsufficientStock:
        return status.Error(codes.FailedPrecondition, err.Error())

    case err == service.ErrInvalidTransition:
        return status.Error(codes.FailedPrecondition, err.Error())

    case err == service.ErrQuantityOverflow:
        return status.Error(codes.OutOfRange, err.Error())

    default:
        return status.Error(codes.Internal, "internal server error")
    }
}
