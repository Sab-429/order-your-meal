package types

type Stock struct {
	ProductId        int64
	TotalQuantity    int64
	ReservedQuantity int64
	PricePoisa       int64
}

func (s *Stock) AvailableQuantity() int64 {
	return s.TotalQuantity - s.ReservedQuantity
}

type ReservationStatus string


const (
    ReservationReserved  ReservationStatus = "RESERVED"
    ReservationReleased  ReservationStatus = "RELEASED"
    ReservationConfirmed ReservationStatus = "CONFIRMED"
)


type Reservation struct {
    ID      string
    OrderID int64
    Items   map[int64]int64
    Status  ReservationStatus
}
