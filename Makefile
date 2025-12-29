# iSCSI NAS Provisioner Makefile

BINARY_NAME := iscsi-provisioner
IMAGE_NAME := iscsi-nas-provisioner
IMAGE_TAG ?= latest
REGISTRY ?= 

# Go parameters
GOOS ?= linux
GOARCH ?= amd64
CGO_ENABLED := 0

# Build directories
BIN_DIR := bin

.PHONY: all build clean test docker-build docker-push deploy verify fmt vet lint help

all: verify build

help:
	@echo "Available targets:"
	@echo "  build        - Build the Go binary"
	@echo "  clean        - Remove build artifacts"
	@echo "  test         - Run unit tests"
	@echo "  verify       - Run fmt, vet, and lint checks"
	@echo "  fmt          - Format Go source files"
	@echo "  vet          - Run go vet"
	@echo "  docker-build - Build Docker image"
	@echo "  docker-push  - Push Docker image to registry"
	@echo "  deploy       - Deploy to OpenShift/Kubernetes"
	@echo "  preflight    - Run preflight checks"

## Build targets

build: $(BIN_DIR)
	@echo "Building $(BINARY_NAME)..."
	CGO_ENABLED=$(CGO_ENABLED) GOOS=$(GOOS) GOARCH=$(GOARCH) go build -a -o $(BIN_DIR)/$(BINARY_NAME) .
	@echo "Binary created: $(BIN_DIR)/$(BINARY_NAME)"

$(BIN_DIR):
	mkdir -p $(BIN_DIR)

clean:
	@echo "Cleaning up..."
	rm -rf $(BIN_DIR)
	go clean -cache

## Test and verification targets

test:
	@echo "Running tests..."
	go test -v ./...

test-coverage:
	@echo "Running tests with coverage..."
	go test -v -coverprofile=cover.out ./...
	go tool cover -html=cover.out -o cover.html

fmt:
	@echo "Formatting code..."
	go fmt ./...

vet:
	@echo "Running go vet..."
	go vet ./...

lint:
	@echo "Running linter..."
	@which golangci-lint > /dev/null || (echo "golangci-lint not found, skipping lint" && exit 0)
	golangci-lint run

verify: fmt vet
	@echo "Verification complete"

## Module management

mod-tidy:
	@echo "Tidying Go modules..."
	go mod tidy

mod-download:
	@echo "Downloading Go modules..."
	go mod download

mod-verify:
	@echo "Verifying Go modules..."
	go mod verify

## Container targets

docker-build:
	@echo "Building Docker image..."
	docker build -t $(IMAGE_NAME):$(IMAGE_TAG) .

docker-build-podman:
	@echo "Building with Podman..."
	podman build -t $(IMAGE_NAME):$(IMAGE_TAG) .

docker-push:
	@if [ -z "$(REGISTRY)" ]; then \
		echo "Error: REGISTRY is not set. Example: make docker-push REGISTRY=quay.io/username"; \
		exit 1; \
	fi
	@echo "Pushing to $(REGISTRY)/$(IMAGE_NAME):$(IMAGE_TAG)..."
	docker tag $(IMAGE_NAME):$(IMAGE_TAG) $(REGISTRY)/$(IMAGE_NAME):$(IMAGE_TAG)
	docker push $(REGISTRY)/$(IMAGE_NAME):$(IMAGE_TAG)

## Deployment targets

deploy:
	@echo "Deploying to cluster..."
	kubectl apply -k deploy/

deploy-dev:
	@echo "Deploying development overlay..."
	kubectl apply -k deploy/overlays/development/

deploy-prod:
	@echo "Deploying production overlay..."
	kubectl apply -k deploy/overlays/production/

undeploy:
	@echo "Removing deployment..."
	kubectl delete -k deploy/ --ignore-not-found

## Validation targets

preflight:
	@echo "Running preflight checks..."
	./scripts/preflight-check.sh

validate:
	@echo "Validating setup..."
	./scripts/validate-setup.sh

## Development helpers

run-local: build
	@echo "Running locally..."
	ENABLE_LEADER_ELECTION=false ./$(BIN_DIR)/$(BINARY_NAME)

logs:
	kubectl logs -n iscsi-provisioner -l app=iscsi-provisioner -f

describe:
	kubectl describe -n iscsi-provisioner deployment/iscsi-provisioner

events:
	kubectl get events -n iscsi-provisioner --sort-by='.lastTimestamp'
