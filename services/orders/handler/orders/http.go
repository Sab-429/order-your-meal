package handler

import (
	"fmt"
	"net/http"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
	"github.com/Sab-429/kitchen/services/common/util"
	"github.com/Sab-429/kitchen/services/orders/types"
)


type OrdersHTTPHandler struct {
	ordersService types.OrderService
}

func NewHTTPOrdersHandler(orderService types.OrderService) *OrdersHTTPHandler {
	handler := &OrdersHTTPHandler{
		ordersService: orderService,
	}
	return handler
}

func (h *OrdersHTTPHandler) RegisterRouter(router *http.ServeMux) {
	router.HandleFunc("POST /orders", h.CreateOrder)
}
func (h *OrdersHTTPHandler) CreateOrder(w http.ResponseWriter, r *http.Request) {
	var req orders.CreateOrderRequest
	err := util.ParseJSON(r, &req)
	if err != nil {
		util.WriteError(w, http.StatusBadRequest, err)
		return
	}

	if req.CustomerId == 0 || req.ProductId == 0 || req.Quantity == 0 {
		util.WriteError(w, http.StatusBadRequest, fmt.Errorf("customer_id, product_id and quantity are required"))
		return
	}

	//Build the domain object the service expects
	order := &orders.Order{
		CustomerId: req.CustomerId,
		ProductId: req.ProductId,
		Quantity: req.Quantity,
	}

	if err := h.ordersService.CreateOrder(r.Context(), order); err != nil {
		util.WriteError(w, http.StatusInternalServerError, err)
		return
	}

	util.WriteJSON(w, http.StatusCreated, map[string]any {
		"status": "success",
		"order_id": order.OrderId,
	})
}
