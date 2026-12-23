package main

import (
	"context"
	"database/sql"
	"log"
	"os"
	"time"

	_ "github.com/lib/pq"
	"github.com/joho/godotenv"
	"github.com/Sab-429/kitchen/services/orders/client"
)

func main() {
	_ = godotenv.Load()

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		log.Fatal("DATABASE_URL is not set. Define it in .env or your environment.")
	}

	db, err := sql.Open("postgres", dbURL)
	if err != nil {
		log.Fatalf("failed to open database: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("failed to ping database: %v", err)
	}
	log.Println("Connected to orders database")

	// Wire inventory client for product price lookup and stock reservation
	inventoryCli, err := client.NewInventoryClient("localhost:50053")
	if err != nil {
		log.Fatalf("failed to create inventory client: %v", err)
	}
	defer inventoryCli.Close()

	httpServer := NewHTTPServer(":8000", db, inventoryCli)
	go httpServer.Run()

	gRPCServer := NewgRPCServer(":50051", db, inventoryCli)
	gRPCServer.Run()
}
