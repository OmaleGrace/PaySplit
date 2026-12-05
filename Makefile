.PHONY: run build test vet tidy migrate fmt lint

APP=./cmd/api

run:
	go run $(APP)

build:
	go build -o bin/paysplit $(APP)

test:
	go test ./...

vet:
	go vet ./...

tidy:
	go mod tidy

fmt:
	gofmt -w .

migrate:
	./scripts/migrate.sh

check: fmt vet test
