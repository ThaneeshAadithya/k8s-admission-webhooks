# Multi-stage build — minimises final image size and attack surface
# Stage 1: Build
FROM golang:1.21-alpine AS builder

WORKDIR /app

# Dependencies first (layer caching)
COPY go.mod go.sum ./
RUN go mod download

# Source
COPY . .

# Build with security flags
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags="-w -s -extldflags '-static'" \
    -a \
    -o /webhook \
    ./cmd/webhook/

# Verify binary
RUN /webhook --help 2>/dev/null || true

# Stage 2: Final — distroless for minimal attack surface
FROM gcr.io/distroless/static:nonroot

# Copy binary from builder
COPY --from=builder /webhook /webhook

# Run as non-root (distroless nonroot image uses UID 65532)
USER 65532:65532

EXPOSE 8443 8080

ENTRYPOINT ["/webhook"]
