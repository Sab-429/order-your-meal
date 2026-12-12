package main

import (
	"context"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"time"

	orders "github.com/Sab-429/kitchen/services/common/genProto/orders"
)

type httpServer struct {
	addr string
}

func NewHTTPServer(addr string) *httpServer {
	return &httpServer{addr: addr}
}


func (s *httpServer) Run() error {
    router := http.NewServeMux()

    conn := NewgRPCClient(":50051")
    defer conn.Close()

    c := orders.NewOrdersServiceClient(conn)

    // Display form and orders
    router.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {

        ctx, cancel := context.WithTimeout(
            r.Context(), 2*time.Second,
        )
        defer cancel()

        res, err := c.GetOrders(ctx, &orders.GetOrdersRequest{
            CustomerId: 1,
        })

        if err != nil {
            http.Error(w, err.Error(), http.StatusInternalServerError)
            return
        }

        t := template.Must(
            template.New("orders").Parse(ordersTemplate),
        )

        if err := t.Execute(w, res.GetOrders()); err != nil {
            log.Printf("template error: %v", err)
        }
    })

    // Create order using form input
    router.HandleFunc("/orders", func(w http.ResponseWriter, r *http.Request) {

        if r.Method != http.MethodPost {
            http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
            return
        }

        if err := r.ParseForm(); err != nil {
            http.Error(w, "Invalid form", http.StatusBadRequest)
            return
        }

        customerID, err := strconv.ParseInt(r.FormValue("customerId"), 10, 32)
        if err != nil || customerID <= 0 {
            http.Error(w, "Invalid customer ID", http.StatusBadRequest)
            return
        }

        productID, err := strconv.ParseInt(r.FormValue("productId"), 10, 32)
        if err != nil || productID <= 0 {
            http.Error(w, "Invalid product ID", http.StatusBadRequest)
            return
        }

        quantity, err := strconv.ParseInt(r.FormValue("quantity"), 10, 32)
        if err != nil || quantity <= 0 {
            http.Error(w, "Invalid quantity", http.StatusBadRequest)
            return
        }

        ctx, cancel := context.WithTimeout(
            r.Context(), 2*time.Second,
        )
        defer cancel()

        _, err = c.CreateOrder(ctx, &orders.CreateOrderRequest{
            CustomerId: int32(customerID),
            ProductId:  int32(productID),
            Quantity:   int32(quantity),
        })

        if err != nil {
            http.Error(w, "Create order failed: "+err.Error(),
                http.StatusInternalServerError)
            return
        }

        // Redirect to homepage after successful creation
        http.Redirect(w, r, "/", http.StatusSeeOther)
    })

    log.Println("Starting server on", s.addr)

    return http.ListenAndServe(s.addr, router)
}


var ordersTemplate = `
<!DOCTYPE html>
<html>
<head>
    <title>Kitchen Orders</title>
</head>
<body>
    <h1>Create New Order</h1>

    <form action="/orders" method="POST">
        <label>Customer ID:</label>
        <input type="number" name="customerId" required>
        <br><br>

        <label>Product ID:</label>
        <input type="number" name="productId" required>
        <br><br>

        <label>Quantity:</label>
        <input type="number" name="quantity" min="1" required>
        <br><br>

        <button type="submit">Create Order</button>
    </form>

    <hr>

    <h2>Orders List</h2>

    <table border="1">
        <tr>
            <th>Order ID</th>
            <th>Customer ID</th>
            <th>Quantity</th>
        </tr>

        {{range .}}
        <tr>
            <td>{{.OrderId}}</td>
            <td>{{.CustomerId}}</td>
            <td>{{.Quantity}}</td>
        </tr>
        {{end}}
    </table>
</body>
</html>`
