package main

import (
	"context"
	"database/sql"
	"log"
	"net/http"

	handler "github.com/Sab-429/kitchen/services/orders/handler/orders"
	"github.com/Sab-429/kitchen/services/orders/service"
)

type httpServer struct {
	addr string
	db   *sql.DB
}

func NewHTTPServer(addr string, db *sql.DB) *httpServer {
	return &httpServer{addr: addr, db: db}
}

func (s *httpServer) Run() error {
	router := http.NewServeMux()

	orderService := service.NewOrderService(s.db)
	if err := orderService.InitSchema(context.Background()); err != nil {
		return err
	}
	orderHandler := handler.NewHTTPOrdersHandler(orderService)

	orderHandler.RegisterRouter(router)

	log.Println("Starting server on", s.addr)
	return http.ListenAndServe(s.addr, router)
}
