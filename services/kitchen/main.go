package main

import (
	"log"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func NewgRPCClient(addr string) *grpc.ClientConn{
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err !=  nil {
		log.Fatalf("failed to connect to orders service: %v", err)
	}

	return conn
}

func main() {
	httpServer := NewHTTPServer(":1000")
	httpServer.Run()
}
