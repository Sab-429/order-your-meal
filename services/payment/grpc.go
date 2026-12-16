package main

import (
	"log"
	"net"

	handler "github.com/Sab-429/kitchen/services/payment/handler/payments"
	"github.com/Sab-429/kitchen/services/payment/service"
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
	paymentService := service.NewPaymentService()

	handler.NewPaymentsgRPCService(
		gRPCServer,
		paymentService,
	)

	log.Printf("gRPC server running on port %s", s.addr)

	return gRPCServer.Serve(listener)
}
