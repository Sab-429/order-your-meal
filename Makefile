gen:
	@protoc \
		--proto_path=protobuf \
		--go_out=services/common/genProto/orders \
		--go_opt=paths=source_relative \
		--go-grpc_out=services/common/genProto/orders \
		--go-grpc_opt=paths=source_relative \
		protobuf/order.proto