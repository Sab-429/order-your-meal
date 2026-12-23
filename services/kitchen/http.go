package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
)

type httpServer struct {
	addr string
}

func NewHTTPServer(addr string) *httpServer {
	return &httpServer{addr: addr}
}

func (s *httpServer) Run() error {
	router := http.NewServeMux()

	conn := NewgRPCClient(":50051")
	defer conn.Close()

	c := orders.NewOrdersServiceClient(conn)

	router.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		var req orders.CreateOrderRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if req.CustomerId <= 0 {
			http.Error(w, "invalid customer ID", http.StatusBadRequest)
			return
		}
		if req.ProductId <= 0 {
			http.Error(w, "invalid product ID", http.StatusBadRequest)
			return
		}
		if req.Quantity <= 0 {
			http.Error(w, "invalid quantity", http.StatusBadRequest)
			return
		}

		log.Printf("POST /orders customerId=%d productId=%d quantity=%d amountPoisa=%d",
			req.CustomerId, req.ProductId, req.Quantity, req.AmountPoisa)

		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		res, err := c.CreateOrder(ctx, &orders.CreateOrderRequest{
			CustomerId:  req.CustomerId,
			ProductId:   req.ProductId,
			Quantity:    req.Quantity,
			AmountPoisa: req.AmountPoisa,
		})

		if err != nil {
			log.Printf("Create order failed: %v", err)
			http.Error(w, "create order failed: "+err.Error(),
				http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{
			"status":  res.GetStatus(),
			"orderId": res.GetOrderId(),
		})
	})

	log.Println("Starting server on", s.addr)

	return http.ListenAndServe(s.addr, router)
}
