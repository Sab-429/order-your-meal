package service

import (
	"context"
	"errors"
	"fmt"
	"sync"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
)

type PaymentService struct {
	mu     sync.RWMutex
	nextID int32
	payments []*payments.Payment
}

func NewPaymentService() *PaymentService {
	return &PaymentService{nextID: 1}
}


func (s *PaymentService) CreatePayment(ctx context.Context, payment *payments.Payment) error{
	if payment == nil {
		return errors.New("payment cannot be nil")
	}

	if payment.GetOrderId() <= 0 ||
    	payment.GetCustomerId() <= 0 ||
    	payment.GetAmount() <= 0 {
    	return errors.New("invalid payment details")
    }
	s.mu.Lock()
	defer s.mu.Unlock()
	payment.PaymentId = s.nextID

	payment.Status = "SUCCESS"
    payment.TransactionId = fmt.Sprintf("TXN-%d", s.nextID)
	s.nextID++

	s.payments = append(s.payments, payment)
	return nil
}

func (s *PaymentService) GetPayment(ctx context.Context, PaymentId int32) (*payments.Payment, error) {

	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, p := range s.payments {
		if p.GetPaymentId() == PaymentId {
			return p, nil
		}
	}
	return nil, errors.New("payment not found")
}

func (s *PaymentService) GetPayments(ctx context.Context, OrderID int32) ([]*payments.Payment, error) {

	s.mu.RLock()
	defer s.mu.RUnlock()

	var result []*payments.Payment

	for _, p := range s.payments {
		if p.GetOrderId() == OrderID {
			result = append(result, p)
		}
	}
	return result, nil
}
