package main

import (
	"context"
	"database/sql"
	"log"
	"net"

	handler "github.com/Sab-429/kitchen/services/payment/handler/payments"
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

	// register GRPC services
	paymentService := service.NewPaymentService(s.db, orderClient)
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
