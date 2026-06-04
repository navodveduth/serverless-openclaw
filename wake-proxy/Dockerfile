FROM golang:1.22-alpine AS builder
WORKDIR /app
COPY go.mod ./
RUN go mod download
COPY . .
RUN go mod tidy && CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /wake-proxy ./cmd/wake-proxy

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /wake-proxy /wake-proxy
EXPOSE 8080 9090
ENTRYPOINT ["/wake-proxy"]
