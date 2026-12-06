package main

func main() {
	gRPCServer := NewgRPCServer(":50051")
	gRPCServer.Run()
}
