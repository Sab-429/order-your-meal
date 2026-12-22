package main

import (
	"context"
	"database/sql"
	"log"
	"net"

	handler "github.com/Sab-429/kitchen/services/orders/handler/orders"
	"github.com/Sab-429/kitchen/services/orders/service"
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

	// register GRPC services
	orderService := service.NewOrderService(s.db)
	if err := orderService.InitSchema(context.Background()); err != nil {
		return err
	}
	handler.NewgRPCOrdersService(gRPCServer, orderService)

	log.Printf("gRPC server running on port %s", s.addr)

	return gRPCServer.Serve(listener)
}
