.PHONY: help build test lint docker-build docker-push deploy

IMG     ?= ECR_REGISTRY/k8s-admission-webhooks
TAG     ?= latest
BINARY  := bin/webhook

help:
	@echo "Targets:"
	@echo "  build         Build the webhook binary"
	@echo "  test          Run all unit tests"
	@echo "  test-race     Run tests with race detector"
	@echo "  lint          Run golangci-lint"
	@echo "  docker-build  Build container image"
	@echo "  docker-push   Push container image"
	@echo "  deploy        Deploy to current kubectl context"

build:
	CGO_ENABLED=0 go build -ldflags="-w -s" -o $(BINARY) ./cmd/webhook/

test:
	go test ./... -v -count=1 -timeout=5m

test-race:
	go test ./... -v -race -count=1 -timeout=5m

test-cover:
	go test ./... -coverprofile=coverage.out -covermode=atomic
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report: coverage.html"

lint:
	golangci-lint run ./...

docker-build:
	docker build -t $(IMG):$(TAG) .
	@echo "Built: $(IMG):$(TAG)"

docker-push: docker-build
	docker push $(IMG):$(TAG)

deploy:
	./scripts/deploy.sh $(TAG)

manifests-validate:
	kubectl apply --dry-run=client -f deploy/manifests/

.PHONY: help build test test-race test-cover lint docker-build docker-push deploy manifests-validate
