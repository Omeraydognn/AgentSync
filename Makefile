BINARY := agentsync
GO := go

.PHONY: build test clean install docker

build:
	$(GO) build -o $(BINARY) ./cmd/agentsync

test:
	$(GO) test -v -race ./...

install:
	$(GO) install ./cmd/agentsync

docker:
	docker build -t agentsync-server:latest .

clean:
	rm -f $(BINARY)
