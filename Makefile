.PHONY: run build test vet tidy migrate fmt lint e2e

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

# End-to-end check against a local PostgreSQL + fake Paystack (see scripts/e2e_local.py).
e2e: build
	python3 scripts/e2e_local.py
