package main

import (
	"log"
	"net/http"

	handler "github.com/Sab-429/kitchen/services/orders/handler/orders"
	"github.com/Sab-429/kitchen/services/orders/service"
)

type httpServer struct {
	addr string
}

func NewhttpServer(addr string) *httpServer {
	return &httpServer{addr : addr}
}

func (s *httpServer) Run() error {
	router := http.NewServeMux()

	orderService := service.NewOrderService()
	orderHandler := handler.NewHttpOrdersHandler(orderService)

	orderHandler.RegisterRouter(router)

	log.Println("Starting server on", s.addr)
	return http.ListenAndServe(s.addr, router)
}


