package main

import (
	"context"
	"database/sql"
	"log"
	"net"
	"os"

	handler "github.com/Sab-429/kitchen/services/payment/handler/payments"
	invclient "github.com/Sab-429/kitchen/services/orders/client"
	"github.com/Sab-429/kitchen/services/payment/client"
	"github.com/Sab-429/kitchen/services/payment/service"
	"google.golang.org/grpc"
)

type gRPCServer struct {
	addr string
	db   *sql.DB
}

func NewgRPCServer(addr string, db *sql.DB) *gRPCServer {
	return &gRPCServer{addr: addr, db: db}
}

func (s *gRPCServer) Run() error {
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		log.Fatalf("Failed to listen: %v", err)
	}
	gRPCServer := grpc.NewServer()

	// Wire the orders gRPC client so payment can verify orders before charging.
	orderClient, err := client.NewOrderClient("localhost:50051")
	if err != nil {
		log.Fatalf("failed to create orders client: %v", err)
	}
	defer orderClient.Close()

	// Wire the inventory client so payment can confirm/release stock.
	inventoryCli, err := invclient.NewInventoryClient("localhost:50053")
	if err != nil {
		log.Fatalf("failed to create inventory client: %v", err)
	}
	defer inventoryCli.Close()

	razorpayKeyID := os.Getenv("RAZORPAY_KEY_ID")
	razorpayKeySecret := os.Getenv("RAZORPAY_KEY_SECRET")
	if razorpayKeyID == "" || razorpayKeySecret == "" {
		log.Printf("WARNING: Razorpay keys not set. Using test-mode defaults.")
		razorpayKeyID = "rzp_test_default"
		razorpayKeySecret = "test_secret_default"
	}

	// register GRPC services
	paymentService := service.NewPaymentService(s.db, orderClient, inventoryCli, razorpayKeyID, razorpayKeySecret)
	if err := paymentService.InitSchema(context.Background()); err != nil {
		log.Fatalf("failed to init schema: %v", err)
	}
	handler.NewPaymentsgRPCService(
		gRPCServer,
		paymentService,
	)

	log.Printf("gRPC server running on port %s", s.addr)

	return gRPCServer.Serve(listener)
}
