# Build stage
FROM golang:1.27-alpine AS builder

WORKDIR /app

# Install build dependencies
RUN apk add --no-cache git

# Copy go mod and sum files
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build the application
# The version comes from the VERSION file (.git is not part of the build context)
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags "-X main.version=$(cat VERSION 2>/dev/null || echo 'dev')" -o artifact-server ./cmd/artifact-server

# Final stage
FROM alpine:3.23

WORKDIR /app

# Add a non-root user
RUN addgroup -S mlc && adduser -S mlc -G mlc

# Copy the binary from the builder stage
COPY --from=builder /app/artifact-server .

# Create artifacts directory and set permissions
RUN mkdir -p /app/data && chown -R mlc:mlc /app/data

USER mlc

# Expose ports: 8080 for SSE/MCP, 9590 for gRPC/Connect
EXPOSE 8080 9590

# Listens on all interfaces of the container, so the server refuses to start
# without authentication: set ARTIFACT_GRPC_TOKEN or ARTIFACT_AUTH_ENDPOINT.
ENTRYPOINT ["./artifact-server"]
CMD ["-addr", "0.0.0.0:8080", "-grpc-addr", "0.0.0.0:9590", "-data-dir", "/app/data"]
