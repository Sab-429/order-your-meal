package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net"

	pb "github.com/Sab-429/kitchen/services/common/genProto/inventory"
	inventoryHandler "github.com/Sab-429/kitchen/services/inventory/handler/inventory"
	service "github.com/Sab-429/kitchen/services/inventory/service"

	"google.golang.org/grpc"
)

func StartGRPCServer(port string, db *sql.DB) error {

	lis, err := net.Listen("tcp", port)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", port, err)
	}

	grpcServer := grpc.NewServer()

	inventoryService := service.NewInventoryService(db)
	if err := inventoryService.InitSchema(context.Background()); err != nil {
		return fmt.Errorf("failed to init schema: %w", err)
	}

	handler := inventoryHandler.NewInventoryHandler(
		inventoryService,
	)

	pb.RegisterInventoryServiceServer(
		grpcServer,
		handler,
	)

	log.Println("Inventory gRPC server running on", port)

	if err := grpcServer.Serve(lis); err != nil {
		return fmt.Errorf("inventory grpc server failed: %w", err)
	}

	return nil
}
