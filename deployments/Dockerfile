# ── Build stage ──────────────────────────────────────────────────────────────
FROM golang:1.23-alpine AS builder

RUN apk --no-cache add git

WORKDIR /app

# Download dependencies first for layer caching.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags="-s -w -X main.version=$(git describe --tags --always 2>/dev/null || echo dev)" \
    -o /edgeflow ./cmd/edgeflow

# ── Runtime stage ────────────────────────────────────────────────────────────
FROM alpine:3.19

RUN apk --no-cache add ca-certificates

COPY --from=builder /edgeflow /usr/local/bin/edgeflow
COPY configs/edgeflow.yaml /etc/edgeflow/edgeflow.yaml

EXPOSE 8080 9090

ENTRYPOINT ["edgeflow"]
CMD ["-config", "/etc/edgeflow/edgeflow.yaml"]
