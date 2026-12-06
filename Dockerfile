# Build stage
FROM golang:1.23-alpine AS builder
WORKDIR /src
RUN apk add --no-cache ca-certificates git
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/paysplit ./cmd/api

# Runtime stage
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && addgroup -S paysplit && adduser -S -G paysplit paysplit
WORKDIR /app
COPY --from=builder /out/paysplit /app/paysplit
COPY internal/db/migrations /app/internal/db/migrations
USER paysplit
EXPOSE 8080
ENV PORT=8080
ENTRYPOINT ["/app/paysplit"]
