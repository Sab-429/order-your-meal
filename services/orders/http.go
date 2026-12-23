package main

import (
	"context"
	"database/sql"
	"log"
	"net/http"

	handler "github.com/Sab-429/kitchen/services/orders/handler/orders"
	"github.com/Sab-429/kitchen/services/orders/service"
	"github.com/Sab-429/kitchen/services/orders/client"
)

type httpServer struct {
	addr           string
	db             *sql.DB
	inventoryCli   *client.InventoryClient
}

func NewHTTPServer(addr string, db *sql.DB, inventoryCli *client.InventoryClient) *httpServer {
	return &httpServer{addr: addr, db: db, inventoryCli: inventoryCli}
}

func (s *httpServer) Run() error {
	router := http.NewServeMux()

	orderService := service.NewOrderService(s.db, s.inventoryCli)
	if err := orderService.InitSchema(context.Background()); err != nil {
		return err
	}
	orderHandler := handler.NewHTTPOrdersHandler(orderService)

	orderHandler.RegisterRouter(router)

	log.Println("Starting server on", s.addr)
	return http.ListenAndServe(s.addr, router)
}
