# Build stage
FROM registry.access.redhat.com/ubi9/go-toolset:1.21 AS builder

USER root
WORKDIR /build

# Copy go mod files first for better caching
COPY go.mod go.sum ./
RUN go mod download || true

# Copy source code
COPY . .

# Ensure dependencies are complete and build
RUN go mod tidy && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -a -o iscsi-provisioner .

# Runtime stage - minimal image
FROM registry.access.redhat.com/ubi9/ubi-micro:latest

WORKDIR /

# Copy the binary from builder
COPY --from=builder /build/iscsi-provisioner /iscsi-provisioner

# Run as non-root user (matches deployment securityContext)
USER 65532:65532

ENTRYPOINT ["/iscsi-provisioner"]
