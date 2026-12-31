BINARY  := agentsync
VERSION ?= $(shell sed -n 's/^var version = "\(.*\)"/\1/p' cmd/agentsync/main.go)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build install test check loadtest docker clean

build: ## Build ./agentsync
	go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/agentsync

install:
	go install -trimpath -ldflags="$(LDFLAGS)" ./cmd/agentsync

test:
	go test -race ./...

check: ## Everything a pull request has to pass
	@test -z "$$(gofmt -l .)" || { echo "run gofmt on:"; gofmt -l .; exit 1; }
	go vet ./...
	go test -race ./...

loadtest: build ## 1000 clients in one room for 30 seconds, against a local server
	@./$(BINARY) server --listen 127.0.0.1:9900 & pid=$$!; trap "kill $$pid" EXIT; sleep 1; \
	go run ./tools/loadtest --server ws://127.0.0.1:9900/ws --clients 1000 --rate 20 --churn 10

docker:
	docker build --build-arg VERSION=$(VERSION) -t agentsync-server .

clean:
	rm -f $(BINARY)
