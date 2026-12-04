.PHONY: proto run-rest run-grpc run-click-worker test bench db-up db-upgrade db-seed db-bench db-down

# Генерация gRPC кода
proto:
	@mkdir -p gen
	protoc --go_out=gen --go_opt=paths=source_relative \
	       --go-grpc_out=gen --go-grpc_opt=paths=source_relative \
	       proto/urls.proto

# Запуск REST сервера
run-rest:
	go run cmd/rest/main.go

# Запуск gRPC сервера
run-grpc:
	go run cmd/grpc/main.go

run-click-worker:
	go run cmd/click-worker/main.go

# Тесты
test:
	go test -v ./...

# Protocol benchmarks (start both REST and gRPC servers first)
bench:
	go test -v -bench=. -benchmem ./benchmark/

# PostgreSQL tuning stack
db-up:
	docker compose up -d

db-upgrade:
	PGPASSWORD=app psql -h localhost -p 5432 -U app -d urls -f db/upgrade-sis4.sql

db-seed:
	PGPASSWORD=app psql -h localhost -p 5432 -U app -d urls -f db/seed.sql

db-bench:
	db/run-benchmark.sh

db-down:
	docker compose down -v