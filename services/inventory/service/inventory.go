package inventory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"

	"github.com/Sab-429/kitchen/services/inventory/types"
)

var (
	ErrInvalidProductID    = errors.New("invalid product ID")
	ErrInvalidQuantity     = errors.New("quantity must be positive")
	ErrStockNotFound       = errors.New("stock not found")
	ErrInsufficientStock   = errors.New("insufficient stock")
	ErrInvalidReservation  = errors.New("invalid reservation")
	ErrReservationNotFound = errors.New("reservation not found")
	ErrReservationConflict = errors.New("reservation ID already used with different data")
	ErrInvalidTransition   = errors.New("invalid reservation state transition")
	ErrQuantityOverflow    = errors.New("quantity overflow")
)

type InventoryService struct {
	mu           sync.RWMutex
	stock        map[int64]*types.Stock
	reservations map[string]*types.Reservation
}

func NewInventoryService() *InventoryService {
	return &InventoryService{
		stock:        make(map[int64]*types.Stock),
		reservations: make(map[string]*types.Reservation),
	}
}

func (s *InventoryService) AddStock(ctx context.Context, productId int64, quantity int64) (*types.Stock, error) {

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if productId <= 0 {
		return nil, ErrInvalidProductID
	}

	if quantity <= 0 {
		return nil, ErrInvalidQuantity
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	item, exists := s.stock[productId]

	if !exists {
		item = &types.Stock{
			ProductId: productId,
		}
		s.stock[productId] = item
	}
	if item.TotalQuantity > math.MaxInt64-quantity {
		return nil, ErrQuantityOverflow
	}
	item.TotalQuantity += quantity

	result := *item
	return &result, nil
}
func (s *InventoryService) GetStock(ctx context.Context, productID int64) (*types.Stock, error) {

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if productID <= 0 {
		return nil, ErrInvalidProductID
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	item, exists := s.stock[productID]
	if !exists {
		return nil, ErrStockNotFound
	}

	result := *item
	return &result, nil
}

func (s *InventoryService) ReserveStock(ctx context.Context, reservationID string, orderID int64, items map[int64]int64,) (*types.Reservation, error) {

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if reservationID == "" || orderID <= 0 || len(items) == 0 {
		return nil, ErrInvalidReservation
	}

	requested := make(map[int64]int64, len(items))

	for productId, quantity := range items {
		if productId <= 0 {
			return nil, ErrInvalidProductID
		}

		if quantity <= 0 {
			return nil, ErrInvalidQuantity
		}
		requested[productId] = quantity
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, exists := s.reservations[reservationID]

	if exists {
		if existing.OrderID != orderID || !sameItems(existing.Items, requested) {
			return nil, ErrReservationConflict
		}

		if existing.Status != types.ReservationReserved {
			return nil, ErrInvalidTransition
		}
		return cloneReservation(existing), nil
	}

	productIDs := make([]int64, 0, len(requested))

	for productID := range requested {
		productIDs = append(productIDs, productID)
	}

	sort.Slice(productIDs, func(i, j int) bool {
        return productIDs[i] < productIDs[j]
    })

	for _, productID := range productIDs {
		quantity := requested[productID]

		stock, exists := s.stock[productID]

		if !exists {
			return nil, fmt.Errorf("%w: product %d", ErrStockNotFound, productID,)
		}
		if stock.AvailableQuantity() < quantity {
			return nil, fmt.Errorf("%w: product %d", ErrInsufficientStock, productID)
		}
	}
	for _, productID := range productIDs {
		s.stock[productID].ReservedQuantity += requested[productID]
	}

	reservation := &types.Reservation{
		ID: reservationID,
		OrderID: orderID,
		Items: requested,
		Status:types.ReservationReserved,
	}
	s.reservations[reservationID] = reservation
	return cloneReservation(reservation), nil
}


func (s *InventoryService) ReleaseStock(ctx context.Context, reservationID string,) (*types.Reservation, error) {

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if reservationID == "" {
		return nil, ErrInvalidReservation
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	reservation, exists := s.reservations[reservationID]

	if !exists {
		return nil, ErrReservationNotFound
	}
	if reservation.Status == types.ReservationReleased {
		return cloneReservation(reservation), nil
	}

	if reservation.Status != types.ReservationReserved {
		return nil, ErrInvalidTransition
	}

	for productID, quantity := range reservation.Items {
		stock := s.stock[productID]
		stock.ReservedQuantity -= quantity
	}

	reservation.Status = types.ReservationReleased
	return cloneReservation(reservation), nil
}

func (s *InventoryService) ConfirmStock(ctx context.Context, reservationID string) (*types.Reservation, error) {

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reservationID == "" {
		return nil, ErrInvalidReservation
	}
	s.mu.Lock()
    defer s.mu.Unlock()

    reservation, exists := s.reservations[reservationID]

    if !exists {
        return nil, ErrReservationNotFound
    }

    // Idempotent confirmation.
    if reservation.Status == types.ReservationConfirmed {
        return cloneReservation(reservation), nil
    }

    if reservation.Status != types.ReservationReserved {
        return nil, ErrInvalidTransition
    }

    for productID, quantity := range reservation.Items {
        stock := s.stock[productID]

        stock.ReservedQuantity -= quantity
        stock.TotalQuantity -= quantity
    }

    reservation.Status = types.ReservationConfirmed

    return cloneReservation(reservation), nil
}

func sameItems(a, b map[int64]int64) bool {
    if len(a) != len(b) {
        return false
    }

    for productID, quantity := range a {
        if b[productID] != quantity {
            return false
        }
    }

    return true
}


func cloneReservation(r *types.Reservation) *types.Reservation {
    items := make(map[int64]int64, len(r.Items))

    for productID, quantity := range r.Items {
        items[productID] = quantity
    }

    return &types.Reservation{
        ID:      r.ID,
        OrderID: r.OrderID,
        Items:   items,
        Status:  r.Status,
    }
}
