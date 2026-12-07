package main

func main() {
	httpServer := NewHttpServer(":8000")
	go httpServer.Run()


	gRPCServer := NewgRPCServer(":50051")
	gRPCServer.Run()
}
