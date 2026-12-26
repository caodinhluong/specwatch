FROM golang:1.23-alpine AS builder
WORKDIR /src
RUN apk add --no-cache ca-certificates
# Dependencies come from go.mod + go.sum as committed; the build never rewrites them.
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -mod=readonly -trimpath -o /out/specwatch-control-plane ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget && adduser -D -u 10001 specwatch
WORKDIR /app
COPY --from=builder /out/specwatch-control-plane /usr/local/bin/specwatch-control-plane
USER specwatch
EXPOSE 8080
CMD ["specwatch-control-plane"]
