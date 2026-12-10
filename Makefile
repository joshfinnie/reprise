.PHONY: dev run build test lint fmt docker

dev:
	go tool air

run:
	go run ./cmd/reprise serve

build:
	go build -o reprise ./cmd/reprise

test:
	go test -race ./...

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...

fmt:
	gofmt -w .

docker:
	docker build -t reprise .
