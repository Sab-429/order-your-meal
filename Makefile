run-orders:
	@go run services/orders/*.go

run-kitchen:
	@go run services/kitchen/*.go

run-payment:
	@go run services/payment/*.go

run-inventory:
	@go run services/inventory/*.go

run-all:
	@go run services/orders/*.go & \
	go run services/kitchen/*.go & \
	go run services/payment/*.go & \
	go run services/inventory/*.go & \
	wait

gen:
	@protoc \
		--proto_path=protobuf \
		--go_out=services/common/genProto/orders \
		--go_opt=paths=source_relative \
		--go-grpc_out=services/common/genProto/orders \
		--go-grpc_opt=paths=source_relative \
		protobuf/order.proto

gen_payment:
	@protoc \
		--proto_path=protobuf \
		--go_out=services/common/genProto/payments \
		--go_opt=paths=source_relative \
		--go-grpc_out=services/common/genProto/payments \
		--go-grpc_opt=paths=source_relative \
		protobuf/payment.proto

gen_inventory:
	protoc \
		--proto_path=protobuf \
		--go_out=services/common/genProto/inventory \
		--go_opt=paths=source_relative \
		--go-grpc_out=services/common/genProto/inventory \
		--go-grpc_opt=paths=source_relative \
		protobuf/inventory.proto
