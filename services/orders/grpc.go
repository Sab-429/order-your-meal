package main

import (
	"log"
	"net"

	handler "github.com/Sab-429/kitchen/services/orders/handler/orders"
	"github.com/Sab-429/kitchen/services/orders/service"
	"google.golang.org/grpc"
)

type gRPCServer struct {
	addr string
}

func NewgRPCServer(addr string) *gRPCServer {
	return &gRPCServer{addr: addr}
}

func (s *gRPCServer) Run() error {
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		log.Fatalf("Failed to listen: %v", err)
	}
	gRPCServer := grpc.NewServer()

	//register GRPC services
	orderService := service.NewOrderService()
	handler.NewgRPCOrdersService(gRPCServer, orderService)

	log.Println("gRPC server running on port %s", s.addr)

	return gRPCServer.Serve(listener)
}
