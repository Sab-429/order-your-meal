package main

func main() {
	gRPCServer := NewgRPCServer(":50052")
	gRPCServer.Run()
}
