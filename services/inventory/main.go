package main

import "log"

func main() {
	if err := StartGRPCServer(":50053"); err != nil {
		log.Fatalf("failed to start inventory gRPC server: %v", err)
	}
}
