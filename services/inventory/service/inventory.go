package inventory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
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

// InventoryService persists stock and reservations in PostgreSQL (Neon).
type InventoryService struct {
	mu sync.RWMutex
	db *sql.DB
}

func NewInventoryService(db *sql.DB) *InventoryService {
	return &InventoryService{db: db}
}

// InitSchema creates the stocks, reservations, and reservation_items tables.
// Includes ALTER TABLE migrations for existing databases.
func (s *InventoryService) InitSchema(ctx context.Context) error {
	const q = `
		CREATE TABLE IF NOT EXISTS stocks (
			product_id        BIGINT PRIMARY KEY,
			total_quantity    BIGINT NOT NULL DEFAULT 0 CHECK (total_quantity >= 0),
			reserved_quantity BIGINT NOT NULL DEFAULT 0 CHECK (reserved_quantity >= 0),
			price_poisa       BIGINT NOT NULL DEFAULT 0,
			updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		ALTER TABLE stocks ADD COLUMN IF NOT EXISTS price_poisa BIGINT NOT NULL DEFAULT 0;
		CREATE TABLE IF NOT EXISTS reservations (
			reservation_id TEXT PRIMARY KEY,
			order_id       BIGINT NOT NULL,
			status         TEXT NOT NULL DEFAULT 'RESERVED',
			created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE TABLE IF NOT EXISTS reservation_items (
			reservation_id TEXT NOT NULL REFERENCES reservations(reservation_id) ON DELETE CASCADE,
			product_id     BIGINT NOT NULL,
			quantity       BIGINT NOT NULL CHECK (quantity > 0),
			PRIMARY KEY (reservation_id, product_id)
		);
		CREATE INDEX IF NOT EXISTS idx_reservations_order_id ON reservations(order_id);
		CREATE INDEX IF NOT EXISTS idx_reservation_items_product ON reservation_items(product_id);
	`
	if _, err := s.db.ExecContext(ctx, q); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	return nil
}

// AddStock adds quantity to a product's stock (creates the stock row if absent).
func (s *InventoryService) AddStock(ctx context.Context, productId int64, quantity int64, pricePoisa int64) (*types.Stock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if productId <= 0 {
		return nil, ErrInvalidProductID
	}
	if quantity <= 0 {
		return nil, ErrInvalidQuantity
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Lock the stock row (or insert if missing) to prevent concurrent double-adds.
	const upsert = `
		INSERT INTO stocks (product_id, total_quantity, reserved_quantity, price_poisa, updated_at)
		VALUES ($1, $2, 0, $3, NOW())
		ON CONFLICT (product_id) DO UPDATE
			SET total_quantity = stocks.total_quantity + $2,
			    price_poisa = COALESCE(NULLIF(stocks.price_poisa, 0), $3),
			    updated_at = NOW()
		RETURNING product_id, total_quantity, reserved_quantity, price_poisa
	`
	var stock types.Stock
	if err := tx.QueryRowContext(ctx, upsert, productId, quantity, pricePoisa).Scan(
		&stock.ProductId, &stock.TotalQuantity, &stock.ReservedQuantity, &stock.PricePoisa,
	); err != nil {
		return nil, fmt.Errorf("add stock: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit add stock: %w", err)
	}
	log.Printf("added stock product_id=%d quantity=%d total=%d reserved=%d price_poisa=%d",
		productId, quantity, stock.TotalQuantity, stock.ReservedQuantity, stock.PricePoisa)
	return &stock, nil
}

// GetStock returns the current stock for a product.
func (s *InventoryService) GetStock(ctx context.Context, productID int64) (*types.Stock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if productID <= 0 {
		return nil, ErrInvalidProductID
	}

	const q = `
		SELECT product_id, total_quantity, reserved_quantity, price_poisa
		FROM stocks
		WHERE product_id = $1
	`
	var stock types.Stock
	if err := s.db.QueryRowContext(ctx, q, productID).Scan(
		&stock.ProductId, &stock.TotalQuantity, &stock.ReservedQuantity, &stock.PricePoisa,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrStockNotFound
		}
		return nil, fmt.Errorf("get stock: %w", err)
	}
	return &stock, nil
}

// GetProductPrice returns the price of a product in poisa.
func (s *InventoryService) GetProductPrice(ctx context.Context, productID int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if productID <= 0 {
		return 0, ErrInvalidProductID
	}

	const q = `
		SELECT price_poisa
		FROM stocks
		WHERE product_id = $1
	`
	var pricePoisa int64
	if err := s.db.QueryRowContext(ctx, q, productID).Scan(&pricePoisa); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrStockNotFound
		}
		return 0, fmt.Errorf("get product price: %w", err)
	}
	return pricePoisa, nil
}

// ReserveStock atomically reserves stock for one or more products within a transaction.
// It locks the stock rows (FOR UPDATE) so concurrent reservations cannot oversell.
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

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Idempotency: if this reservation already exists with the same data, return it.
	const checkExisting = `
		SELECT status FROM reservations WHERE reservation_id = $1
	`
	var existingStatus string
	if err := tx.QueryRowContext(ctx, checkExisting, reservationID).Scan(&existingStatus); err == nil {
		// Reservation exists — validate it matches.
		const checkItems = `
			SELECT product_id, quantity FROM reservation_items
			WHERE reservation_id = $1 ORDER BY product_id
		`
		rows, err := tx.QueryContext(ctx, checkItems, reservationID)
		if err != nil {
			return nil, fmt.Errorf("check reservation items: %w", err)
		}
		defer rows.Close()
		existingItems := make(map[int64]int64)
		var existingOrderID int64
		// Fetch order_id from reservations table
		if err := tx.QueryRowContext(ctx, `SELECT order_id FROM reservations WHERE reservation_id=$1`, reservationID).Scan(&existingOrderID); err != nil {
			return nil, fmt.Errorf("get reservation order_id: %w", err)
		}
		for rows.Next() {
			var pid int64
			var qty int64
			if err := rows.Scan(&pid, &qty); err != nil {
				return nil, fmt.Errorf("scan reservation item: %w", err)
			}
			existingItems[pid] = qty
		}
		if existingOrderID != orderID || !sameItems(existingItems, requested) {
			return nil, ErrReservationConflict
		}
		if existingStatus != string(types.ReservationReserved) {
			return nil, ErrInvalidTransition
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit existing reservation: %w", err)
		}
		return &types.Reservation{
			ID:      reservationID,
			OrderID: existingOrderID,
			Items:   existingItems,
			Status:  types.ReservationStatus(existingStatus),
		}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check existing reservation: %w", err)
	}

	// Sort product IDs for deterministic lock ordering (prevents deadlocks).
	productIDs := make([]int64, 0, len(requested))
	for productID := range requested {
		productIDs = append(productIDs, productID)
	}
	sort.Slice(productIDs, func(i, j int) bool { return productIDs[i] < productIDs[j] })

	// Validate stock and lock rows.
	for _, productID := range productIDs {
		quantity := requested[productID]
		var total, reserved int64
		err := tx.QueryRowContext(ctx,
			`SELECT total_quantity, reserved_quantity FROM stocks WHERE product_id = $1 FOR UPDATE`,
			productID,
		).Scan(&total, &reserved)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("%w: product %d", ErrStockNotFound, productID)
			}
			return nil, fmt.Errorf("lock stock: %w", err)
		}
		if total-reserved < quantity {
			return nil, fmt.Errorf("%w: product %d (available=%d requested=%d)",
				ErrInsufficientStock, productID, total-reserved, quantity)
		}
	}

	// Insert reservation and items, decrement available stock.
	const insReservation = `
		INSERT INTO reservations (reservation_id, order_id, status)
		VALUES ($1, $2, $3)
	`
	if _, err := tx.ExecContext(ctx, insReservation, reservationID, orderID, types.ReservationReserved); err != nil {
		return nil, fmt.Errorf("insert reservation: %w", err)
	}

	const insItem = `
		INSERT INTO reservation_items (reservation_id, product_id, quantity)
		VALUES ($1, $2, $3)
	`
	const updStock = `
		UPDATE stocks
		SET reserved_quantity = reserved_quantity + $2, updated_at = NOW()
		WHERE product_id = $1
	`
	for _, productID := range productIDs {
		quantity := requested[productID]
		if _, err := tx.ExecContext(ctx, insItem, reservationID, productID, quantity); err != nil {
			return nil, fmt.Errorf("insert reservation item: %w", err)
		}
		if _, err := tx.ExecContext(ctx, updStock, productID, quantity); err != nil {
			return nil, fmt.Errorf("update stock reserve: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit reserve stock: %w", err)
	}

	log.Printf("reserved stock reservation_id=%s order_id=%d items=%v", reservationID, orderID, requested)
	return &types.Reservation{
		ID:      reservationID,
		OrderID: orderID,
		Items:   requested,
		Status:  types.ReservationReserved,
	}, nil
}

// ReleaseStock releases a reservation, returning reserved quantity back to available stock.
// Idempotent: releasing an already-released reservation is a no-op.
func (s *InventoryService) ReleaseStock(ctx context.Context, reservationID string,) (*types.Reservation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reservationID == "" {
		return nil, ErrInvalidReservation
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Lock the reservation row.
	var orderID int64
	var status string
	if err := tx.QueryRowContext(ctx,
		`SELECT order_id, status FROM reservations WHERE reservation_id = $1 FOR UPDATE`,
		reservationID,
	).Scan(&orderID, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrReservationNotFound
		}
		return nil, fmt.Errorf("lock reservation: %w", err)
	}

	// Idempotent: already released.
	if status == string(types.ReservationReleased) {
		items, _ := s.fetchReservationItems(ctx, tx, reservationID)
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit release (idempotent): %w", err)
		}
		return &types.Reservation{
			ID:      reservationID,
			OrderID: orderID,
			Items:   items,
			Status:  types.ReservationReleased,
		}, nil
	}

	if status != string(types.ReservationReserved) {
		return nil, ErrInvalidTransition
	}

	items, err := s.fetchReservationItems(ctx, tx, reservationID)
	if err != nil {
		return nil, fmt.Errorf("fetch reservation items: %w", err)
	}

	// Return reserved quantity to available stock.
	const updStock = `
		UPDATE stocks
		SET reserved_quantity = reserved_quantity - $2, updated_at = NOW()
		WHERE product_id = $1
	`
	for productID, quantity := range items {
		if _, err := tx.ExecContext(ctx, updStock, productID, quantity); err != nil {
			return nil, fmt.Errorf("update stock release: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE reservations SET status = $1 WHERE reservation_id = $2`,
		types.ReservationReleased, reservationID,
	); err != nil {
		return nil, fmt.Errorf("update reservation status: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit release stock: %w", err)
	}

	log.Printf("released stock reservation_id=%s order_id=%d", reservationID, orderID)
	return &types.Reservation{
		ID:      reservationID,
		OrderID: orderID,
		Items:   items,
		Status:  types.ReservationReleased,
	}, nil
}

// ConfirmStock confirms a reservation, moving reserved quantity to consumed (total_quantity - quantity).
// Idempotent: confirming an already-confirmed reservation is a no-op.
func (s *InventoryService) ConfirmStock(ctx context.Context, reservationID string) (*types.Reservation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reservationID == "" {
		return nil, ErrInvalidReservation
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var orderID int64
	var status string
	if err := tx.QueryRowContext(ctx,
		`SELECT order_id, status FROM reservations WHERE reservation_id = $1 FOR UPDATE`,
		reservationID,
	).Scan(&orderID, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrReservationNotFound
		}
		return nil, fmt.Errorf("lock reservation: %w", err)
	}

	// Idempotent: already confirmed.
	if status == string(types.ReservationConfirmed) {
		items, _ := s.fetchReservationItems(ctx, tx, reservationID)
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit confirm (idempotent): %w", err)
		}
		return &types.Reservation{
			ID:      reservationID,
			OrderID: orderID,
			Items:   items,
			Status:  types.ReservationConfirmed,
		}, nil
	}

	if status != string(types.ReservationReserved) {
		return nil, ErrInvalidTransition
	}

	items, err := s.fetchReservationItems(ctx, tx, reservationID)
	if err != nil {
		return nil, fmt.Errorf("fetch reservation items: %w", err)
	}

	// Move reserved quantity to consumed: decrement both reserved and total.
	const updStock = `
		UPDATE stocks
		SET reserved_quantity = reserved_quantity - $2,
		    total_quantity = total_quantity - $2,
		    updated_at = NOW()
		WHERE product_id = $1
	`
	for productID, quantity := range items {
		if _, err := tx.ExecContext(ctx, updStock, productID, quantity); err != nil {
			return nil, fmt.Errorf("update stock confirm: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE reservations SET status = $1 WHERE reservation_id = $2`,
		types.ReservationConfirmed, reservationID,
	); err != nil {
		return nil, fmt.Errorf("update reservation status: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit confirm stock: %w", err)
	}

	log.Printf("confirmed stock reservation_id=%s order_id=%d", reservationID, orderID)
	return &types.Reservation{
		ID:      reservationID,
		OrderID: orderID,
		Items:   items,
		Status:  types.ReservationConfirmed,
	}, nil
}

// fetchReservationItems reads all items for a reservation within a transaction.
func (s *InventoryService) fetchReservationItems(ctx context.Context, tx *sql.Tx, reservationID string) (map[int64]int64, error) {
	const q = `
		SELECT product_id, quantity FROM reservation_items
		WHERE reservation_id = $1 ORDER BY product_id
	`
	rows, err := tx.QueryContext(ctx, q, reservationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make(map[int64]int64)
	for rows.Next() {
		var pid, qty int64
		if err := rows.Scan(&pid, &qty); err != nil {
			return nil, err
		}
		items[pid] = qty
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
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
