package main

import (
	"log"
	"net"

)

type gRPCServer struct {
	addr  string
}

func NewgRPCServer(addr string) * gRPCServer {
	return &gRPCServer{addr: addr}
}

func (s *NewgRPCServer) Run() error {
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		log.Fatalf("Failed to listen: %v", err)
	}
	gRPCServer := grpc.NewServer()

	//register GRPC services
	orderService := service.NewOrderService()
	handler.NewgRPCOrdersService(gRPCServer, orderService)

	log.Printf("gRPC server running on port %s", s.addr)

	return gRPCServer.Serve(listener)
}
