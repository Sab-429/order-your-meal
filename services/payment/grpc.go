package main

import (
	"context"
	"database/sql"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	payments "github.com/Sab-429/kitchen/services/common/genProto/payments"
	invclient "github.com/Sab-429/kitchen/services/orders/client"
	"github.com/Sab-429/kitchen/services/payment/client"
	handler "github.com/Sab-429/kitchen/services/payment/handler/payments"
	"github.com/Sab-429/kitchen/services/payment/service"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type gRPCServer struct {
	addr string
	db   *sql.DB
}

func NewgRPCServer(addr string, db *sql.DB) *gRPCServer {
	return &gRPCServer{addr: addr, db: db}
}

func authInterceptor(internalToken string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (interface{}, error) {
		if info.FullMethod == payments.PaymentService_PaymentWebhook_FullMethodName {
			return h(ctx, req) // authenticated by HMAC signature
		}
		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "missing metadata")
		}
		tokens := md.Get("x-internal-token")
		if len(tokens) == 0 || tokens[0] != internalToken {
			return nil, status.Error(codes.Unauthenticated, "invalid service token")
		}
		return h(ctx, req)
	}
}

func (s *gRPCServer) Run() error {
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		log.Fatalf("Failed to listen: %v", err)
	}

	razorpayKeyID := os.Getenv("RAZORPAY_KEY_ID")
	razorpayKeySecret := os.Getenv("RAZORPAY_KEY_SECRET")
	webhookSecret := os.Getenv("RAZORPAY_WEBHOOK_SECRET")
	internalToken := os.Getenv("PAYMENT_SERVICE_TOKEN")
	if razorpayKeyID == "" || razorpayKeySecret == "" || webhookSecret == "" || internalToken == "" {
		log.Fatal("RAZORPAY_KEY_ID, RAZORPAY_KEY_SECRET, RAZORPAY_WEBHOOK_SECRET, and PAYMENT_SERVICE_TOKEN must be set")
	}

	orderClient, err := client.NewOrderClient("localhost:50051")
	if err != nil {
		log.Fatalf("failed to create orders client: %v", err)
	}
	defer orderClient.Close()

	inventoryCli, err := invclient.NewInventoryClient("localhost:50053")
	if err != nil {
		log.Fatalf("failed to create inventory client: %v", err)
	}
	defer inventoryCli.Close()

	paymentService := service.NewPaymentService(s.db, orderClient, inventoryCli, razorpayKeyID, razorpayKeySecret, webhookSecret)
	if err := paymentService.InitSchema(context.Background()); err != nil {
		log.Fatalf("failed to init schema: %v", err)
	}

	bgCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go paymentService.StartOutboxWorker(bgCtx, 5*time.Second)
	go paymentService.StartReconciler(bgCtx, 1*time.Minute)

	// HTTP endpoint for Razorpay webhooks (#13)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhooks/razorpay", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		err = paymentService.HandleWebhook(r.Context(), &payments.PaymentWebhookRequest{
			RazorpayEventId:   r.Header.Get("X-Razorpay-Event-Id"),
			RazorpaySignature: r.Header.Get("X-Razorpay-Signature"),
			Payload:           string(body),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	go func() {
		log.Println("Webhook HTTP server running on :8082")
		if err := http.ListenAndServe(":8082", mux); err != nil {
			log.Printf("webhook server stopped: %v", err)
		}
	}()

	srv := grpc.NewServer(grpc.UnaryInterceptor(authInterceptor(internalToken)))
	handler.NewPaymentsgRPCService(srv, paymentService)
	log.Printf("gRPC server running on port %s", s.addr)
	return srv.Serve(listener)
}
