.PHONY: dev run build test lint fmt docker post

dev:
	go tool air

run:
	go run ./cmd/reprise serve

build:
	go build -ldflags "-X main.version=$$(git describe --tags --always --dirty 2>/dev/null || echo dev)" -o reprise ./cmd/reprise

test:
	go test -race ./...

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...

fmt:
	gofmt -w .

docker:
	docker build -t reprise .

post:
	@go run ./cmd/reprise post $(if $(ACCOUNT),-user $(ACCOUNT)) $(if $(PERIOD),-period $(PERIOD)) $(if $(LIMIT),-limit $(LIMIT))
